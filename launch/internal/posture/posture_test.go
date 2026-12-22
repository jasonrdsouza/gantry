package posture

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParse(t *testing.T) {
	out := `checking things
ok TLS key exchange is X25519MLKEM768
warn the leaf key is P-256
warn a CA key is P-256 [by 2027-03-15]
warn admin keys are Ed25519 [waiting: OpenSSH 10.6 in Fedora]
FAIL sshd allows sha1 [by 2027-01-01]
okay this is not a finding
`
	fs := Parse(out)
	if len(fs) != 5 {
		t.Fatalf("got %d findings: %+v", len(fs), fs)
	}
	if fs[0].Level != OK || fs[0].Text != "TLS key exchange is X25519MLKEM768" {
		t.Errorf("ok line: %+v", fs[0])
	}
	if fs[1].Level != Warn || !fs[1].By.IsZero() || fs[1].Waiting != "" {
		t.Errorf("plain warning: %+v", fs[1])
	}
	if fs[2].Text != "a CA key is P-256" || !fs[2].By.Equal(day("2027-03-15")) {
		t.Errorf("dated warning: %+v", fs[2])
	}
	if fs[3].Text != "admin keys are Ed25519" || fs[3].Waiting != "OpenSSH 10.6 in Fedora" {
		t.Errorf("waiting warning: %+v", fs[3])
	}
	if fs[4].Level != Fail || !fs[4].By.IsZero() || fs[4].Text != "sshd allows sha1" {
		t.Errorf("a failure drops its date: %+v", fs[4])
	}
}

func TestJudge(t *testing.T) {
	first := day("2027-01-01")
	checks := func() []Check {
		return []Check{
			{ID: "tls", Findings: []Finding{{Level: OK, Text: "fine"}}},
			{ID: "cert", Findings: []Finding{
				{Level: Warn, Text: "leaf is P-256"},
				{Level: Warn, Text: "CA is P-256", By: day("2027-03-15")},
				{Level: Warn, Text: "admin key", Waiting: "OpenSSH 10.6"},
			}},
		}
	}

	// First run: everything is new, nothing has failed.
	r, seen := Judge(checks(), Seen{}, first)
	if r.OK != 1 || r.Warn != 3 || r.Fail != 0 {
		t.Fatalf("first run: ok %d warn %d fail %d", r.OK, r.Warn, r.Fail)
	}
	leaf := r.Checks[1].Findings[0]
	if !leaf.Since.Equal(first) || !leaf.By.Equal(first.Add(Grace)) {
		t.Errorf("undated warning gets Grace: %+v", leaf)
	}
	if !r.Checks[1].Findings[2].By.IsZero() {
		t.Errorf("a waiting warning has no date: %+v", r.Checks[1].Findings[2])
	}

	// On the CA's date it fails; the leaf still has time.
	r, seen = Judge(checks(), seen, day("2027-03-15"))
	ca := r.Checks[1].Findings[1]
	if ca.Level != Fail || !ca.Escalated || !ca.Since.Equal(first) {
		t.Errorf("dated warning past its date: %+v", ca)
	}
	if r.Checks[1].Findings[0].Level != Warn || r.Fail != 1 {
		t.Errorf("leaf should still warn: %+v (fail %d)", r.Checks[1].Findings[0], r.Fail)
	}

	// Grace after first seen, the leaf fails too; the waiting one never does.
	r, seen = Judge(checks(), seen, first.Add(Grace))
	if r.Checks[1].Findings[0].Level != Fail || r.Checks[1].Findings[2].Level != Warn {
		t.Errorf("after grace: %+v", r.Checks[1].Findings)
	}
	if !strings.Contains(r.Lines(), "FAIL cert: leaf is P-256 (a warning since 2027-01-01") {
		t.Errorf("journal lines:\n%s", r.Lines())
	}

	// Fixed, then back: the clock starts again.
	fixed := checks()
	fixed[1].Findings = fixed[1].Findings[2:]
	_, seen = Judge(fixed, seen, first.Add(Grace+time.Hour))
	later := first.Add(Grace + 2*time.Hour)
	r, _ = Judge(checks(), seen, later)
	if f := r.Checks[1].Findings[0]; f.Level != Warn || !f.Since.Equal(later) {
		t.Errorf("a finding that went away starts again: %+v", f)
	}
}

func script(t *testing.T, dir, name, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	script(t, dir, "10-good", "#!/bin/sh\n# title: A good check\n# ref: https://example.org/why\necho \"ok inventory at $GANTRY_INVENTORY\"\necho \"warn soon [by 2027-03-15]\"\n", 0o755)
	script(t, dir, "20-broken", "#!/bin/sh\necho 'FAIL half done'\nexit 3\n", 0o755)
	script(t, dir, "30-silent", "#!/bin/sh\necho nothing to say\n", 0o755)
	script(t, dir, "40-not-executable", "#!/bin/sh\necho ok\n", 0o644)
	script(t, dir, ".hidden", "#!/bin/sh\necho ok\n", 0o755)

	cs, err := Run(context.Background(), dir, []string{"GANTRY_INVENTORY=/x/inventory.json"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 {
		t.Fatalf("ran %d checks: %+v", len(cs), cs)
	}
	good := cs[0]
	if good.ID != "10-good" || good.Title != "A good check" || good.Ref != "https://example.org/why" {
		t.Errorf("header: %+v", good)
	}
	if good.Error != "" || len(good.Findings) != 2 || good.Findings[0].Text != "inventory at /x/inventory.json" {
		t.Errorf("findings: %+v", good)
	}
	if cs[1].Error == "" || len(cs[1].Findings) != 1 || cs[1].Level() != Fail {
		t.Errorf("a check that exits non-zero fails, keeping what it printed: %+v", cs[1])
	}
	if cs[2].Error != "printed no ok, warn or FAIL line" || cs[2].Title != "30-silent" {
		t.Errorf("a check with no findings fails: %+v", cs[2])
	}
	r, _ := Judge(cs, Seen{}, day("2027-01-01"))
	if r.OK != 0 || r.Warn != 1 || r.Fail != 3 {
		t.Errorf("report: ok %d warn %d fail %d\n%s", r.OK, r.Warn, r.Fail, r.Lines())
	}
}

func TestCollect(t *testing.T) {
	root := t.TempDir()
	mk := func(p, body string, mode os.FileMode) {
		full := filepath.Join(root, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	mk("usr/lib/os-release", "VERSION_ID=45\nIMAGE_VERSION=\"20270101.abc1234\"\n", 0o644)
	mk("proc/sys/kernel/osrelease", "6.20.1-300.fc45.x86_64\n", 0o644)
	// This test binary is a Go program: use it as launch and as an
	// experiment's binary.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	prog, _ := os.ReadFile(self)
	mk("usr/bin/launch", string(prog), 0o755)
	rel := "var/cache/launch/releases/app/abc-def"
	mk(rel+"/go.sum", "", 0o644)
	mk(rel+"/web/package-lock.json", "{}", 0o644)
	mk(rel+"/web/node_modules/x/package-lock.json", "{}", 0o644)
	mk(rel+"/bin/app", string(prog), 0o755)
	mk(rel+"/run.sh", "#!/bin/sh\n", 0o755)

	inv := Collect(Sources{
		Root: root, Hostname: "box",
		RPM: func() ([]byte, error) {
			return []byte("openssh\t10.6p1-1.fc45\tx86_64\ngpg-pubkey\tabc-def\t(none)\ncaddy\t2.11.9-1.fc45\tx86_64\n"), nil
		},
		Toolchains:  []byte("go 1.27.5\nesbuild 0.28.2\n"),
		Binaries:    []string{"/usr/bin/launch", "/usr/bin/missing"},
		Experiments: []ExpRef{{Name: "app", Source: "github.com/x/app", Commit: "c0ffee", Release: "abc-def", Dir: "/" + rel}},
	}, day("2027-01-01"))

	if inv.Image != "20270101.abc1234" || inv.Fedora != "45" || inv.Kernel != "6.20.1-300.fc45.x86_64" {
		t.Errorf("os facts: %+v", inv)
	}
	if inv.Toolchains["go"] != "1.27.5" || inv.Toolchains["esbuild"] != "0.28.2" {
		t.Errorf("toolchains: %v", inv.Toolchains)
	}
	if len(inv.Packages) != 2 || inv.Packages[0].Name != "caddy" || inv.Packages[1].Version != "10.6p1-1.fc45" {
		t.Errorf("packages (sorted, no gpg-pubkey): %+v", inv.Packages)
	}
	if len(inv.Binaries) != 1 || inv.Binaries[0].Path != "/usr/bin/launch" || !strings.HasPrefix(inv.Binaries[0].Go, "go1.") {
		t.Errorf("binaries: %+v", inv.Binaries)
	}
	x := inv.Experiments[0]
	want := []string{"/" + rel + "/go.sum", "/" + rel + "/web/package-lock.json"}
	if strings.Join(x.Lockfiles, " ") != strings.Join(want, " ") {
		t.Errorf("lockfiles (node_modules skipped): %v", x.Lockfiles)
	}
	if len(x.Binaries) != 1 || x.Binaries[0].Path != "/"+rel+"/bin/app" {
		t.Errorf("experiment binaries (shell scripts skipped): %+v", x.Binaries)
	}
}
