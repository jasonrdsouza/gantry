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
	handler(file, func() time.Time { return sampleNow }).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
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
		handler("testdata/status.json", time.Now).ServeHTTP(res, httptest.NewRequest("GET", "/healthz", nil))
		if res.Code != 200 {
			t.Errorf("healthz: %d", res.Code)
		}
	}
}

func TestVerdict(t *testing.T) {
	v := view(load(t, "testdata/status.json"), nil, sampleNow)
	if v.Level != Bad || v.Verdict != "1 problem · 3 warnings" {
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
		"bad load 4.50 on 2 CPUs", "bad image is 8d 0h old (limit 7 days)", "bad open alert: gantry-heartbeat.service",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if !v.Stale || v.ImageLevel != Bad || v.Verdict != "5 problems · 1 warning" {
		t.Errorf("stale %v image %s verdict %q", v.Stale, v.ImageLevel, v.Verdict)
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
