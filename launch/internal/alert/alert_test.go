package alert

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitHub is an in-memory slice of the GitHub issues API. listLag hides
// a newly created issue from the open-issue list for that many list calls,
// like the real API did on the box; down makes every request fail.
type fakeGitHub struct {
	mu       sync.Mutex
	issues   []*fakeIssue
	listLag  int
	down     bool
	requests int
}

type fakeIssue struct {
	issue
	comments []string
	hiddenN  int
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if f.down {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Authorization") != "Bearer test-token" {
		http.Error(w, "bad credentials", http.StatusUnauthorized)
		return
	}
	var in map[string]any
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &in)
	}
	p := strings.TrimPrefix(r.URL.Path, "/repos/o/r/issues")
	switch {
	case r.Method == "GET" && p == "":
		out := []issue{}
		for _, is := range f.issues {
			if is.hiddenN > 0 {
				is.hiddenN--
				continue
			}
			if is.State == "open" {
				out = append(out, is.issue)
			}
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == "POST" && p == "":
		is := &fakeIssue{issue: issue{Number: len(f.issues) + 1, Title: in["title"].(string), State: "open"}, hiddenN: f.listLag}
		f.issues = append(f.issues, is)
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(is.issue)
	default:
		parts := strings.Split(strings.Trim(p, "/"), "/")
		n, _ := strconv.Atoi(parts[0])
		if n < 1 || n > len(f.issues) {
			http.NotFound(w, r)
			return
		}
		is := f.issues[n-1]
		switch {
		case r.Method == "GET" && len(parts) == 1:
			json.NewEncoder(w).Encode(is.issue)
		case r.Method == "POST" && len(parts) == 2 && parts[1] == "comments":
			is.comments = append(is.comments, in["body"].(string))
			w.WriteHeader(201)
		case r.Method == "PATCH" && len(parts) == 1:
			is.State = in["state"].(string)
			w.WriteHeader(200)
		default:
			http.NotFound(w, r)
		}
	}
}

type harness struct {
	t   *testing.T
	gh  *fakeGitHub
	a   *Alerter
	now time.Time
	log strings.Builder
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, gh: &fakeGitHub{}, now: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)}
	srv := httptest.NewServer(h.gh)
	t.Cleanup(srv.Close)
	h.a = New(srv.URL, "o/r", "test-token", "box", t.TempDir())
	h.a.Now = func() time.Time { return h.now }
	h.a.Log = &h.log
	return h
}

func (h *harness) fail(unit string) {
	h.t.Helper()
	if err := h.a.Open(unit, h.a.UnitTitle(unit), "it broke"); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) recover(unit string) {
	h.t.Helper()
	if err := h.a.Resolve(unit, h.a.UnitTitle(unit), "recovered"); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) queueLen() int {
	n, _ := filepath.Glob(filepath.Join(h.a.State, "queue", "*.json"))
	return len(n)
}

func (h *harness) markers() int {
	n := 0
	for _, d := range []string{"open", "last"} {
		e, _ := os.ReadDir(filepath.Join(h.a.State, d))
		n += len(e)
	}
	return n
}

func TestFailOpensOneIssueAndRateLimitsComments(t *testing.T) {
	h := newHarness(t)
	h.fail("caddy.service")
	h.fail("caddy.service")
	h.now = h.now.Add(59 * time.Minute)
	h.fail("caddy.service")
	if len(h.gh.issues) != 1 || len(h.gh.issues[0].comments) != 0 {
		t.Fatalf("want 1 issue, 0 comments within the hour; got %d issues, %d comments", len(h.gh.issues), len(h.gh.issues[0].comments))
	}
	if got := h.gh.issues[0].Title; got != "[box] caddy.service failed" {
		t.Errorf("title = %q", got)
	}
	h.now = h.now.Add(2 * time.Minute) // over an hour since the last post
	h.fail("caddy.service")
	if len(h.gh.issues[0].comments) != 1 {
		t.Fatalf("want 1 comment after an hour, got %d", len(h.gh.issues[0].comments))
	}
}

func TestRecoverClosesAndClearsState(t *testing.T) {
	h := newHarness(t)
	h.fail("x.service")
	h.recover("x.service")
	is := h.gh.issues[0]
	if is.State != "closed" || len(is.comments) != 1 || is.comments[0] != "recovered" {
		t.Fatalf("issue state=%s comments=%q", is.State, is.comments)
	}
	if h.markers() != 0 {
		t.Errorf("markers left behind: %d", h.markers())
	}
}

// A unit that succeeds every few minutes must cost nothing when healthy.
func TestRecoverWithNothingOpenMakesNoAPICalls(t *testing.T) {
	h := newHarness(t)
	h.recover("launch-sync.service")
	if h.gh.requests != 0 {
		t.Fatalf("made %d API calls with no open alert", h.gh.requests)
	}
}

// Regression for #10: GitHub's issue list lags a just-created issue.
func TestRecoverRightAfterOpenDespiteListLag(t *testing.T) {
	h := newHarness(t)
	h.gh.listLag = 5
	h.fail("x.service")
	h.recover("x.service")
	if h.gh.issues[0].State != "closed" {
		t.Fatal("recovery missed the just-created issue")
	}
}

func TestQuickRepeatFailuresDontDuplicateDespiteListLag(t *testing.T) {
	h := newHarness(t)
	h.gh.listLag = 5
	h.fail("x.service")
	h.now = h.now.Add(2 * time.Hour)
	h.fail("x.service")
	if len(h.gh.issues) != 1 {
		t.Fatalf("got %d issues, want 1", len(h.gh.issues))
	}
}

// The offline demo from the box: both operations queue, in order, and a
// later flush opens then closes the issue.
func TestOfflineQueuesInOrderAndFlushes(t *testing.T) {
	h := newHarness(t)
	h.gh.down = true
	h.fail("x.service")
	h.now = h.now.Add(time.Second)
	h.recover("x.service")
	if h.queueLen() != 2 {
		t.Fatalf("queued %d operations, want 2", h.queueLen())
	}
	if !strings.Contains(h.log.String(), "queued resolve") {
		t.Errorf("resolve wasn't queued (skipped?):\n%s", h.log.String())
	}
	h.gh.down = false
	h.gh.listLag = 5 // the open and the close land back to back
	if err := h.a.Flush(); err != nil {
		t.Fatal(err)
	}
	if h.queueLen() != 0 || len(h.gh.issues) != 1 || h.gh.issues[0].State != "closed" {
		t.Fatalf("after flush: queue=%d issues=%d", h.queueLen(), len(h.gh.issues))
	}
	if h.markers() != 0 {
		t.Errorf("markers left behind: %d", h.markers())
	}
}

// A new alert waits behind queued ones instead of overtaking them.
func TestNewAlertNeverOvertakesQueue(t *testing.T) {
	h := newHarness(t)
	h.gh.down = true
	h.fail("a.service")
	h.gh.down = false
	h.now = h.now.Add(time.Second)
	h.fail("b.service")
	if len(h.gh.issues) != 2 || h.gh.issues[0].Title != "[box] a.service failed" {
		t.Fatalf("issues out of order: %+v", h.gh.issues)
	}
	if h.queueLen() != 0 {
		t.Fatal("queue not drained")
	}
}

func TestManuallyClosedIssueGetsAFreshOne(t *testing.T) {
	h := newHarness(t)
	h.fail("x.service")
	h.gh.issues[0].State = "closed" // Jason closed it by hand
	h.now = h.now.Add(2 * time.Hour)
	h.fail("x.service")
	if len(h.gh.issues) != 2 || h.gh.issues[1].State != "open" {
		t.Fatalf("want a fresh open issue, got %d issues", len(h.gh.issues))
	}
}

func TestBadTokenQueuesInsteadOfLosingTheAlert(t *testing.T) {
	h := newHarness(t)
	h.a.gh.token = "wrong"
	h.fail("x.service")
	if h.queueLen() != 1 {
		t.Fatalf("want the alert queued, got %d", h.queueLen())
	}
}

// The issue carries no log lines, only a link into the log viewer at the
// unit's own last line (D80).
func TestFailureBodyLinksLogs(t *testing.T) {
	old := Run
	t.Cleanup(func() { Run = old })
	var asked []string
	Run = func(name string, args ...string) string {
		if name == "journalctl" {
			asked = args
			return `{"__CURSOR":"s=abc;i=4a1;b=6d58","MESSAGE":"TOKEN=github_pat_SECRET upload failed"}`
		}
		return map[string]string{"Result": "exit-code", "ExecMainStatus": "3", "ExecMainCode": "1"}[args[2]]
	}
	body := FailureBody("box", "https://logs.example.com", "x.service", "20261204.abc", time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	if strings.Contains(body, "SECRET") || strings.Contains(body, "upload failed") || strings.Contains(body, "```") {
		t.Fatalf("body quotes log lines:\n%s", body)
	}
	for _, want := range []string{"result: `exit-code`, exit status: `3`", "image: `20261204.abc`",
		"(https://logs.example.com/?at=s%3Dabc%3Bi%3D4a1%3Bb%3D6d58&unit=x.service)"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
	if len(asked) == 0 || asked[0] != "_SYSTEMD_UNIT=x.service" {
		t.Errorf("cursor from %v, want the unit's own lines (_SYSTEMD_UNIT=)", asked)
	}
	// No output from the unit: link its last day.
	Run = func(name string, args ...string) string { return "" }
	if l := LogsLink("https://logs.example.com", "y.service"); l != "https://logs.example.com/?unit=y.service&when=24h" {
		t.Errorf("no-cursor link = %s", l)
	}
}

// Several alert processes at once (a sync's alerts, a gantry-recover@ hook, the
// flush timer) must each send a queued entry exactly once. Without the
// lock, two flushes sent the same entry and the second failed removing
// it (found on the box, D51).
func TestConcurrentFlushesSendEachEntryOnce(t *testing.T) {
	h := newHarness(t)
	h.gh.down = true
	for i := 0; i < 6; i++ {
		h.fail(fmt.Sprintf("u%d.service", i))
		h.now = h.now.Add(time.Second)
	}
	h.gh.down = false
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		a := *h.a // another process: same state dir, own log
		a.Log = io.Discard
		wg.Add(1)
		go func() { defer wg.Done(); errs <- a.Flush() }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("flush: %v", err)
		}
	}
	if len(h.gh.issues) != 6 || h.queueLen() != 0 {
		t.Errorf("got %d issues, %d queued; want 6 and 0", len(h.gh.issues), h.queueLen())
	}
}

// Keys name files under the state directory, so one can't point outside it.
// A systemd-escaped unit name has a backslash and still has to alert.
func TestKeysArePlainFileNames(t *testing.T) {
	a := New("http://127.0.0.1:1", "o/r", "t", "h", t.TempDir())
	for _, k := range []string{"", ".", "..", "../last/x", "a/b", "/etc/x"} {
		if err := a.Open(k, "t", "b"); err == nil {
			t.Errorf("Open accepted %q", k)
		}
		if err := a.Resolve(k, "t", "b"); err == nil {
			t.Errorf("Resolve accepted %q", k)
		}
	}
	h := newHarness(t)
	h.fail(`dev-disk-by\x2dlabel.service`)
	if _, err := os.Stat(h.a.path("open", `dev-disk-by\x2dlabel.service`)); err != nil {
		t.Errorf("a unit name with a backslash didn't alert: %v", err)
	}
}
