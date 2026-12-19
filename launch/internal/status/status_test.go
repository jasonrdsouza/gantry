package status

import (
	"github.com/jasonrdsouza/gantry/launch/internal/posture"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, root, rel, content string) string {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFillHostAndAlerts(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	write(t, root, "usr/lib/os-release", "ID=fedora\nVERSION_ID=45\nIMAGE_VERSION=20261208.e110876\n")
	write(t, root, "proc/uptime", "3600.0 7000.1\n")
	write(t, root, "proc/sys/kernel/osrelease", "7.3.8-300.fc45.x86_64\n")
	write(t, root, "proc/stat", "cpu  1 2 3\ncpu0 1 2 3\ncpu1 1 2 3\nintr 5\n")
	write(t, root, "proc/loadavg", "0.50 0.25 0.10 1/153 1919\n")
	write(t, root, "proc/meminfo", "MemTotal:        4000000 kB\nMemFree: 100 kB\nMemAvailable:    3000000 kB\n")
	a := write(t, root, "var/lib/gantry/alerts/open/launch@weather.service", "31\n")
	os.Chtimes(a, now.Add(-2*time.Hour), now.Add(-2*time.Hour))
	write(t, root, "var/lib/gantry/alerts/open/launch-sync.service", "") // queued, number not known yet

	s := &Status{Experiments: []Experiment{
		{Name: "status", Port: 10000, Health: "/healthz"},
		{Name: "site", Static: true},
		{Name: "new", State: NotDeployed},
	}}
	built := time.Date(2026, 12, 8, 17, 57, 0, 0, time.UTC)
	s.Fill(root, Probe{
		Unit: func(u string) UnitInfo {
			return UnitInfo{State: "active", Memory: 42 << 20, MemoryMax: 512 << 20, Restarts: 2, Since: now.Add(-time.Hour)}
		},
		Healthy:    func(int, string) bool { return true },
		Caddy:      func() bool { return true },
		Disk:       func(p string) (uint64, uint64, bool) { return 100 << 30, 31 << 30, p == filepath.Join(root, "var") },
		Bootc:      func() (Bootc, bool) { return Bootc{Built: built, Rollback: "20261207.8a671c0"}, true },
		AlertsRepo: "jasonrdsouza/gantry",
	}, now)

	h := s.Host
	if s.Image != "20261208.e110876" || h.Fedora != "45" || h.Kernel != "7.3.8-300.fc45.x86_64" || h.CPUs != 2 {
		t.Errorf("facts: image %q host %+v", s.Image, h)
	}
	if h.Load != [3]float64{0.5, 0.25, 0.1} || h.MemTotal != 4000000*1024 || h.MemAvailable != 3000000*1024 {
		t.Errorf("load/mem: %+v", h)
	}
	if h.DiskTotal != 100<<30 || h.DiskUsed != 31<<30 || !h.ImageBuilt.Equal(built) || h.Rollback != "20261207.8a671c0" || h.Staged != "" {
		t.Errorf("disk/bootc: %+v", h)
	}
	if want := now.Add(-3600 * time.Second).Truncate(time.Second); !s.Booted.Equal(want) {
		t.Errorf("booted %v, want %v", s.Booted, want)
	}
	if len(s.Alerts) != 2 {
		t.Fatalf("alerts: %+v", s.Alerts)
	}
	for _, a := range s.Alerts {
		switch a.Key {
		case "launch@weather.service":
			if a.Issue != 31 || a.URL != "https://github.com/jasonrdsouza/gantry/issues/31" || !a.Since.Equal(now.Add(-2*time.Hour)) {
				t.Errorf("weather alert: %+v", a)
			}
		case "launch-sync.service":
			if a.Issue != 0 || a.URL != "" {
				t.Errorf("queued alert: %+v", a)
			}
		}
	}
	st := s.Experiments[0]
	if st.State != "active" || !st.Healthy || st.Memory != 42<<20 || st.MemoryMax != 512<<20 || st.Restarts != 2 || st.Since.IsZero() {
		t.Errorf("unit figures: %+v", st)
	}
	if s.Experiments[1].State != "static" || s.Experiments[2].State != NotDeployed || s.Experiments[2].Healthy {
		t.Errorf("static/not deployed: %+v", s.Experiments[1:])
	}
}

// With nothing to read, Fill leaves zeros rather than failing: the page
// shows what it has.
func TestFillMissingSources(t *testing.T) {
	s := &Status{}
	s.Fill(t.TempDir(), Probe{
		Unit: func(string) UnitInfo { return UnitInfo{} }, Healthy: func(int, string) bool { return false },
		Caddy: func() bool { return false }, Disk: func(string) (uint64, uint64, bool) { return 0, 0, false },
		Bootc: func() (Bootc, bool) { return Bootc{}, false },
	}, time.Now())
	if s.Host.CPUs != 0 || s.Host.MemTotal != 0 || s.Alerts != nil || s.Refreshed.IsZero() {
		t.Errorf("%+v", s)
	}
}

func TestMotd(t *testing.T) {
	strip := regexp.MustCompile("\x1b\\[[0-9;]*m")
	s := &Status{Hostname: "dsouza-lab", Image: "20261212.4bf53e2",
		Sync: Sync{Finished: time.Unix(1, 0), OK: true},
		Experiments: []Experiment{
			{Name: "status", URL: "https://status.lab.dsouza.io", State: "active", Healthy: true},
			{Name: "notes", State: NotDeployed},
		}}
	want := "\n  ● gantry 20261212.4bf53e2 · dsouza-lab\n    no open alerts · 1 of 1 experiments healthy\n    https://status.lab.dsouza.io\n\n"
	if got := strip.ReplaceAllString(Motd(s), ""); got != want {
		t.Errorf("healthy:\n%q\nwant\n%q", got, want)
	}
	s.Alerts = []Alert{{Key: "a"}, {Key: "b"}}
	s.Experiments[1] = Experiment{Name: "notes", State: "failed"}
	s.Sync.OK = false
	want = "\n  ● gantry 20261212.4bf53e2 · dsouza-lab\n    2 open alerts · 1 of 2 experiments healthy (notes not) · last sync failed\n    https://status.lab.dsouza.io\n\n"
	if got := strip.ReplaceAllString(Motd(s), ""); got != want {
		t.Errorf("problems:\n%q\nwant\n%q", got, want)
	}
}

func TestWriteMotd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "motd.d", "gantry")
	if err := WriteMotd(path, &Status{Hostname: "h", Image: "i"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "gantry i") {
		t.Errorf("motd %q %v", b, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", st.Mode())
	}
}

func TestReadPosture(t *testing.T) {
	dir := t.TempDir()
	if readPosture(filepath.Join(dir, "report.json")) != nil {
		t.Fatal("no report should mean no posture")
	}
	by := time.Date(2027, 3, 15, 0, 0, 0, 0, time.UTC)
	r := posture.Report{Generated: by.Add(-24 * time.Hour), OK: 1, Warn: 1, Fail: 1, Checks: []posture.Check{
		{ID: "a", Title: "A", Findings: []posture.Finding{{Level: posture.OK, Text: "fine"}}},
		{ID: "b", Title: "B", Ref: "https://example.org", Findings: []posture.Finding{{Level: posture.Warn, Text: "soon", By: by}}},
		{ID: "c", Title: "C", Error: "timed out after 2m0s"},
	}}
	if err := posture.WriteJSON(filepath.Join(dir, "report.json"), r); err != nil {
		t.Fatal(err)
	}
	p := readPosture(filepath.Join(dir, "report.json"))
	if p == nil || p.Checks != 3 || p.OK != 1 || p.Warn != 1 || p.Fail != 1 || len(p.Findings) != 2 {
		t.Fatalf("summary: %+v", p)
	}
	if f := p.Findings[0]; f.Check != "b" || f.Level != "warn" || !f.By.Equal(by) || f.Ref != "https://example.org" {
		t.Errorf("warning: %+v", f)
	}
	if f := p.Findings[1]; f.Check != "c" || f.Level != "fail" || f.Text != "the check timed out after 2m0s" {
		t.Errorf("a broken check: %+v", f)
	}
}
