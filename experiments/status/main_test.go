package main

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

var sampleNow = time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)

func render(t *testing.T, file string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	handler(file, "testdata/posture", func() time.Time { return sampleNow }).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	b, _ := io.ReadAll(rec.Body)
	return string(b)
}

func load(t *testing.T, file string) Status {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var st Status
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestPageWithProblems(t *testing.T) {
	page := render(t, "testdata/status.json")
	for _, want := range []string{
		"dsouza-lab", "20261208.e110876", "20261209.4c1d2e3",
		`href="https://status.lab.dsouza.io"`, `href="https://github.com/jasonrdsouza/gantry/commit/e110876c0ffee"`,
		"failed to build", "launch logs --build weather", `href="#exp-notes"`, "issues/48",
		"booted new image", "--w: 83%", // disk bar
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if res := httptest.NewRecorder(); true {
		handler("testdata/status.json", "testdata/posture", time.Now).ServeHTTP(res, httptest.NewRequest("GET", "/healthz", nil))
		if res.Code != 200 {
			t.Errorf("healthz: %d", res.Code)
		}
	}
}

func TestVerdict(t *testing.T) {
	v := view(load(t, "testdata/status.json"), nil, sampleNow)
	if v.Level != Bad || v.Verdict != "2 problems · 4 warnings" {
		t.Errorf("verdict %q (%s): %+v", v.Verdict, v.Level, v.Problems)
	}
	var texts []string
	for _, p := range v.Problems {
		texts = append(texts, p.Level+" "+p.Text)
	}
	got := strings.Join(texts, "\n")
	for _, want := range []string{
		"warn disk 83% full",
		"bad memory 73% used", // not a problem: below 80%
		"warn weather: release 0123456789ab-53aa1ff2 failed to build",
		"bad notes: not healthy",
	} {
		if strings.HasPrefix(want, "bad memory") {
			if strings.Contains(got, "memory 73%") {
				t.Errorf("memory under the threshold flagged:\n%s", got)
			}
			continue
		}
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	// Each alert belongs to an experiment, so neither is listed again.
	if strings.Contains(got, "open alert") {
		t.Errorf("owned alerts double-counted:\n%s", got)
	}
	exps := map[string]ExpView{}
	for _, e := range v.Experiments {
		exps[e.Name] = e
	}
	if e := exps["weather"]; e.Level != Warn || e.Alert == nil || e.Alert.Issue != 47 || e.Mem == nil || e.Mem.Level != Warn {
		t.Errorf("weather: %+v", e)
	}
	if e := exps["notes"]; e.Level != Bad || e.Status != "failed" || e.Alert == nil || e.Mem != nil {
		t.Errorf("notes: %+v", e)
	}
	if e := exps["status"]; e.Level != OK || e.Status != "healthy" {
		t.Errorf("status: %+v", e)
	}
}

func TestAllGood(t *testing.T) {
	v := view(load(t, "testdata/ok.json"), nil, sampleNow)
	if v.Level != OK || v.Verdict != "All good" || len(v.Problems) != 0 {
		t.Errorf("%q %s %+v", v.Verdict, v.Level, v.Problems)
	}
	if page := render(t, "testdata/ok.json"); !strings.Contains(page, "No open alerts") || !strings.Contains(page, "no update staged") {
		t.Error("all-good page lacks its empty states")
	}
}

func TestThresholdsAndStaleness(t *testing.T) {
	st := load(t, "testdata/ok.json")
	st.Host.DiskUsed = st.Host.DiskTotal * 96 / 100
	st.Host.Load = [3]float64{4.5, 1, 1} // 2.25 per CPU
	st.Host.ImageBuilt = sampleNow.Add(-8 * 24 * time.Hour)
	st.Refreshed = sampleNow.Add(-10 * time.Minute)
	st.Sync.OK, st.Sync.Error = false, "host.toml is invalid\nexperiment[0].name: required"
	st.Alerts = []Alert{{Key: "gantry-heartbeat.service", Issue: 9, Since: sampleNow.Add(-time.Hour)}}
	v := view(st, nil, sampleNow)
	got := ""
	for _, p := range v.Problems {
		got += p.Level + " " + p.Text + "\n"
	}
	for _, want := range []string{
		"bad last sync failed: host.toml is invalid\n", "warn this status is 10m old", "bad disk 9",
		"bad load 4.50 on 2 CPUs", "bad open alert: gantry-heartbeat.service",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	// An old image is shown, never judged (D35).
	if strings.Contains(got, "image") || v.ImageAge != "8d 0h" {
		t.Errorf("image age judged: %q, problems:\n%s", v.ImageAge, got)
	}
	if !v.Stale || v.Verdict != "4 problems · 1 warning" {
		t.Errorf("stale %v verdict %q", v.Stale, v.Verdict)
	}
}

// A healthy experiment's problem line says why it isn't OK: its memory,
// or its open alert, never "healthy".
func TestExperimentWhy(t *testing.T) {
	st := load(t, "testdata/ok.json")
	for i := range st.Experiments {
		if st.Experiments[i].Name == "status" {
			st.Experiments[i].Memory = st.Experiments[i].MemoryMax * 85 / 100
		}
	}
	got := ""
	for _, p := range view(st, nil, sampleNow).Problems {
		got += p.Level + " " + p.Text + "\n"
	}
	if !strings.Contains(got, "warn status: memory 8") || strings.Contains(got, "healthy") {
		t.Errorf("memory:\n%s", got)
	}
	st = load(t, "testdata/ok.json")
	st.Alerts = []Alert{{Key: "launch@status.service", Issue: 7, Since: sampleNow.Add(-time.Hour)}}
	got = ""
	for _, p := range view(st, nil, sampleNow).Problems {
		got += p.Level + " " + p.Text + "\n"
	}
	if !strings.Contains(got, "status: open alert: launch@status.service") || strings.Contains(got, "healthy") {
		t.Errorf("alert:\n%s", got)
	}
}

// Log links (D80): each running experiment's logs and build log, each open
// unit alert, and the footer; none for a static experiment or a
// non-unit alert, and none without a viewer in the status file.
func TestLogLinks(t *testing.T) {
	page := render(t, "testdata/status.json")
	for _, want := range []string{
		`href="https://logs.lab.dsouza.io/?unit=launch%40weather.service">logs</a>`,
		`href="https://logs.lab.dsouza.io/?unit=launch-build-weather.service">build log</a>`,
		`href="https://logs.lab.dsouza.io/?unit=launch%40notes.service">logs</a>`,
		`<a href="https://logs.lab.dsouza.io">logs</a></span></footer>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page missing %s", want)
		}
	}
	st := load(t, "testdata/status.json")
	st.LogsURL = ""
	if logsLink(st.LogsURL, "x.service") != "" {
		t.Error("a link without a viewer")
	}
}

// The feed marks the box's events apart from experiments', links commits
// it was given links for, and links each built-in's run to its log.
func TestActivityFeed(t *testing.T) {
	page := render(t, "testdata/status.json")
	for _, want := range []string{
		`<span class="ev-name">status</span> deployed <a class="mono" href="https://github.com/jasonrdsouza/gantry/commit/e110876aaaabbbbccccddddeeeeffff000011112">e110876</a>`,
		`build of <a class="mono" href="https://github.com/jasonrdsouza/moonshots/commit/0a1b2c3d4e5f60718293a4b5c6d7e8f901234567">0a1b2c3</a> failed`,
		`<li class="ev-box bad"><span class="ev-mark"><svg class="mark bad"`,
		`<a class="ev-log" href="https://logs.lab.dsouza.io/?unit=gantry-backup.service">backup failed after 41s (exit-code)</a>`,
		`<span class="ev-name">weather</span> deployed 9f8e7d6</span>`, // older events, without a link
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %s", want)
		}
	}
	v := view(load(t, "testdata/status.json"), nil, sampleNow)
	if n := strings.Count(page, `class="ev-box `); n != 6 || len(v.Activity) != 11 {
		t.Errorf("%d box events of %d", n, len(v.Activity))
	}
}

func TestPageWithoutFile(t *testing.T) {
	if page := render(t, "testdata/missing.json"); !strings.Contains(page, "No status yet") {
		t.Error("missing file not explained")
	}
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[uint64]string{512: "512 B", 9437184: "9.0 MB", 536870912: "512 MB", 53578039296: "49.9 GB"} {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}

// The Security posture card (D85): failures and warnings due soon reach
// the verdict; other warnings stay on the card; the posture unit's alert
// belongs to the card, not the list of unowned alerts.
func TestPosture(t *testing.T) {
	ok := view(load(t, "testdata/ok.json"), nil, sampleNow)
	if ok.Level != OK || ok.Posture == nil || len(ok.Posture.Items) != 4 {
		t.Fatalf("far-off warnings shouldn't touch the verdict: level %s, %+v", ok.Level, ok.Posture)
	}
	if first := ok.Posture.Items[0]; first.Waiting != "" || first.When != "fails in 90 days" {
		t.Errorf("dated warnings sort before waiting ones: %+v", first)
	}
	if last := ok.Posture.Items[3]; !strings.HasPrefix(last.When, "waiting: Fedora") {
		t.Errorf("waiting warning: %+v", last)
	}

	st := load(t, "testdata/status.json")
	st.Alerts = append(st.Alerts, Alert{Key: PostureUnit, Issue: 99, Since: sampleNow})
	v := view(st, nil, sampleNow)
	var posture []string
	for _, p := range v.Problems {
		if p.Anchor == "posture" {
			posture = append(posture, p.Level+": "+p.Text)
		}
		if strings.Contains(p.Text, "open alert: "+PostureUnit) {
			t.Errorf("the posture alert is listed separately: %v", p)
		}
	}
	want := []string{
		"bad: security posture: Caddy accepts TLS 1.0 for ping.lab.dsouza.io",
		"warn: security posture: a CA in the chain for ping.lab.dsouza.io has a P-256 key, which Chrome stops trusting (fails in 7 days)",
	}
	if strings.Join(posture, "\n") != strings.Join(want, "\n") {
		t.Errorf("posture problems:\n%s\nwant:\n%s", strings.Join(posture, "\n"), strings.Join(want, "\n"))
	}
	if v.Posture.Items[0].Level != Bad || v.Posture.Items[0].When != "failing" {
		t.Errorf("failures first: %+v", v.Posture.Items[0])
	}

	stale := view(load(t, "testdata/ok.json"), nil, sampleNow.Add(4*24*time.Hour))
	if stale.Level != Warn || !strings.Contains(stale.Problems[len(stale.Problems)-1].Text, "last checked 4d") {
		t.Errorf("a stale report should warn: %+v", stale.Problems)
	}

	page := render(t, "testdata/ok.json")
	for _, w := range []string{`id="posture"`, "4 of 8 checks pass", "fails in 90 days", "waiting: Fedora", `href="https://words.filippo.io/nsa-advisory/">why</a>`} {
		if !strings.Contains(page, w) {
			t.Errorf("page lacks %q", w)
		}
	}
	none := load(t, "testdata/ok.json")
	none.Posture = nil
	if v := view(none, nil, sampleNow); v.Posture != nil {
		t.Error("no report, no card data")
	}
}

// The posture page and its files (D87): every check worst first, passing
// ones closed; the inventory with commit links, relative paths and old Go
// builds marked; the raw files served; seen.json not.
func TestPosturePage(t *testing.T) {
	p := posturePage("testdata/posture", load(t, "testdata/status.json"), sampleNow)
	if p.R == nil || p.Inv == nil {
		t.Fatal("report or inventory not read")
	}
	if p.Level != Warn || p.Verdict != "11 warnings" || len(p.Checks) != 13 {
		t.Errorf("verdict %q (%s), %d checks", p.Verdict, p.Level, len(p.Checks))
	}
	if first, last := p.Checks[0], p.Checks[len(p.Checks)-1]; first.Level != Warn || last.Level != OK || first.ID != "backup-encryption" {
		t.Errorf("worst first, then by ID: %s %s ... %s %s", first.ID, first.Level, last.ID, last.Level)
	}
	var trust CheckView
	for _, c := range p.Checks {
		if c.ID == "trust-store" {
			trust = c
		}
	}
	if trust.Count != "4 warnings" || trust.Items[0].When != "fails in 161 days (2027-05-18)" {
		t.Errorf("trust-store: %q %+v", trust.Count, trust.Items[0])
	}
	notes := p.Exps[2]
	if notes.CommitURL != "https://github.com/jasonrdsouza/moonshots/commit/c0ffee1234567890c0ffee1234567890c0ffee12" ||
		strings.Join(notes.Locks, " ") != "go.sum web/package-lock.json" || notes.Progs[0].Shown != "bin/notes" || !notes.Progs[0].Stale {
		t.Errorf("notes: %+v", notes)
	}
	if p.Gantry[0].Stale || p.Exps[1].Progs[0].Stale {
		t.Error("current builds marked stale")
	}

	get := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		handler("testdata/status.json", "testdata/posture", func() time.Time { return sampleNow }).ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		b, _ := io.ReadAll(rec.Body)
		return rec.Code, string(b)
	}
	code, page := get("/posture")
	for _, w := range []string{"11 warnings", `id="trust-store" open`, `<details class="check" id="tls-versions">`, "older than the image's Go", "Packages · 12", `href="posture.json"`, "fails in 161 days"} {
		if code != 200 || !strings.Contains(page, w) {
			t.Errorf("posture page (%d) lacks %q", code, w)
		}
	}
	if code, body := get("/posture.json"); code != 200 || !strings.Contains(body, `"checks"`) {
		t.Errorf("/posture.json: %d", code)
	}
	if code, body := get("/inventory.json"); code != 200 || !strings.Contains(body, `"packages"`) {
		t.Errorf("/inventory.json: %d", code)
	}
	if code, _ := get("/seen.json"); code == 200 {
		t.Error("seen.json is served")
	}
	if !strings.Contains(render(t, "testdata/ok.json"), `href="posture">every check and the inventory</a>`) {
		t.Error("the card doesn't link the posture page")
	}

	empty := posturePage(t.TempDir(), Status{}, sampleNow)
	if empty.R != nil || empty.Inv != nil {
		t.Error("no files, no data")
	}
	rec := httptest.NewRecorder()
	handler("testdata/missing.json", t.TempDir(), time.Now).ServeHTTP(rec, httptest.NewRequest("GET", "/posture", nil))
	if b, _ := io.ReadAll(rec.Body); !strings.Contains(string(b), "Not checked yet") {
		t.Error("an empty posture page should say it hasn't run")
	}
}

func TestOlderGo(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.26.3", "1.27.5", true}, {"1.27.5", "1.27.5", false}, {"1.28.0", "1.27.5", false}, {"1.27", "1.27.1", true}, {"1.27.10", "1.27.9", false}} {
		if olderGo(c.a, c.b) != c.want {
			t.Errorf("olderGo(%s, %s) != %v", c.a, c.b, c.want)
		}
	}
}
