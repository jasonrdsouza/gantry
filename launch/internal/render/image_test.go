package render

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/manifest"
)

var update = flag.Bool("update", false, "rewrite golden files in testdata/")

func fixture(t *testing.T) *hostcfg.Host {
	t.Helper()
	b, err := os.ReadFile("../hostcfg/testdata/valid.toml")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hostcfg.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// Golden test: the rendered files are reviewed as plain text in
// testdata/image/. Run `go test ./internal/render -update` after an
// intended change and review the diff.
func TestImageGolden(t *testing.T) {
	for _, f := range Image(fixture(t)) {
		golden := filepath.Join("testdata", "image", filepath.FromSlash(f.Path))
		got := f.Content
		if f.Link != "" {
			got = "symlink -> " + f.Link + "\n"
		}
		if *update {
			if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%s: %v (run with -update to create)", f.Path, err)
		}
		if got != string(want) {
			t.Errorf("%s differs from golden:\n--- got\n%s--- want\n%s", f.Path, got, want)
		}
	}
}

// Lockout guards: the properties milestone 2 depends on to stay reachable,
// and to keep anything but the admin's keys out.
func TestSSHDHardening(t *testing.T) {
	var sshd, keys string
	for _, f := range Image(fixture(t)) {
		switch f.Path {
		case "etc/ssh/sshd_config.d/40-gantry.conf":
			sshd = f.Content
			if f.Mode != 0o600 {
				t.Errorf("sshd drop-in mode %o, want 600", f.Mode)
			}
		case KeysDir + "/jason.keys":
			keys = f.Content
		}
	}
	for _, want := range []string{
		"PasswordAuthentication no", "KbdInteractiveAuthentication no",
		"PermitRootLogin no", "AuthenticationMethods publickey",
		"AllowUsers jason", "AuthorizedKeysFile /usr/share/gantry/ssh/%u.keys",
	} {
		if !strings.Contains(sshd, want+"\n") {
			t.Errorf("sshd drop-in missing %q", want)
		}
	}
	if !strings.Contains(keys, "ssh-ed25519 ") {
		t.Errorf("authorized keys file has no key:\n%s", keys)
	}
}

func TestWrite(t *testing.T) {
	root := t.TempDir()
	files := Image(fixture(t))
	if err := Write(root, files); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(root, "etc/sudoers.d/gantry-admin"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o440 {
		t.Errorf("sudoers mode %o, want 440", st.Mode().Perm())
	}
	link, err := os.Readlink(filepath.Join(root, "etc/localtime"))
	if err != nil || link != "../usr/share/zoneinfo/America/New_York" {
		t.Errorf("localtime link = %q, %v", link, err)
	}
	if err := Write(root, files); err == nil {
		t.Error("second Write should refuse to overwrite")
	}
}

func TestFirewallZone(t *testing.T) {
	h := fixture(t)
	h.Firewall.SSHFrom = append(h.Firewall.SSHFrom, "2001:db8::/48")
	z := FirewallZone(h).Content
	for _, want := range []string{
		`<zone target="DROP">`,
		`<port protocol="tcp" port="80"/>`, `<port protocol="tcp" port="443"/>`,
		`<rule family="ipv4">` + "\n" + `    <source address="203.0.113.7/32"/>` + "\n" + `    <service name="ssh"/>`,
		`<rule family="ipv6">` + "\n" + `    <source address="2001:db8::/48"/>`,
	} {
		if !strings.Contains(z, want) {
			t.Errorf("zone missing %q:\n%s", want, z)
		}
	}
	if strings.Contains(z, `port="22"`) || strings.Contains(z, `<service name="ssh"/>`+"\n  </zone>") {
		t.Errorf("ssh must only appear inside source-restricted rules:\n%s", z)
	}
}

func TestRebootWindow(t *testing.T) {
	h := fixture(t)
	if _, ok := RebootWindow(h); ok {
		t.Fatal("empty reboot_window must render nothing (stock timer)")
	}
	for _, c := range []struct{ window, cal, delay string }{
		{"04:00-05:00", "OnCalendar=*-*-* 04:00:00", "RandomizedDelaySec=50min"},
		{"23:30-01:00", "OnCalendar=*-*-* 23:30:00", "RandomizedDelaySec=80min"},
		{"04:00-04:05", "OnCalendar=*-*-* 04:00:00", "RandomizedDelaySec=0min"},
	} {
		h.Updates.RebootWindow = c.window
		f, ok := RebootWindow(h)
		if !ok || !strings.Contains(f.Content, c.cal+"\n") || !strings.Contains(f.Content, c.delay+"\n") ||
			!strings.Contains(f.Content, "OnBootSec=\nOnUnitInactiveSec=\n") {
			t.Errorf("%s:\n%s", c.window, f.Content)
		}
	}
}

// Golden test for the files `launch render` writes on the box, for one
// private service (with env, a secret and a limit override) and one public
// static site. Reviewed as plain text in testdata/runtime/.
func TestExperimentGolden(t *testing.T) {
	h := fixture(t)
	svc, err := manifest.Parse([]byte(`
build = "go build -o bin/hello ."
run = "./bin/hello --greeting \"hi $USER\" --pct 50%"
secrets = ["api-key"]

[env]
GREETING = "hello \"world\" 100%"
LOG_LEVEL = "debug"
`))
	if err != nil {
		t.Fatal(err)
	}
	site, err := manifest.Parse([]byte("build = \"esbuild src/main.tsx --bundle --outfile=dist/app.js\"\nstatic = \"dist\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	var files []File
	files = append(files, Experiment(h, Deployed{
		Entry:    hostcfg.Experiment{Name: "hello", Repo: "github.com/example/moonshots", Path: "hello", Branch: "main", MemoryMax: "1G", Domains: []string{"hello.example.org"}},
		Manifest: svc, Port: 10000,
	})...)
	files = append(files, Experiment(h, Deployed{
		Entry:    hostcfg.Experiment{Name: "site", Repo: "github.com/example/site", Branch: "main", Public: true},
		Manifest: site,
	})...)
	// A status page reads some of the box's state (D97); the others don't.
	files = append(files, Experiment(h, Deployed{
		Entry:    hostcfg.Experiment{Name: "status", Repo: "github.com/example/gantry", Path: "experiments/status", Branch: "main", ReadPaths: []string{"/run/gantry", "/var/lib/gantry/posture"}},
		Manifest: svc, Port: 10001,
	})...)
	if len(files) != 5 {
		t.Fatalf("got %d files, want 5 (static sites get no unit drop-in)", len(files))
	}
	for _, f := range files {
		opted := strings.Contains(f.Path, "launch@status.service.d")
		if has := strings.Contains(f.Content, "BindReadOnlyPaths=/run/gantry /var/lib/gantry/posture"); has != opted {
			t.Errorf("%s: box status mounted %v, want %v", f.Path, has, opted)
		}
	}
	for _, f := range files {
		golden(t, filepath.Join("testdata", "runtime", filepath.FromSlash(f.Path)), f.Content)
	}
}

func golden(t *testing.T, file, got string) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs from golden:\n--- got\n%s--- want\n%s", file, got, want)
	}
}

func TestUnitEscape(t *testing.T) {
	if got, want := unitEscape(`a "b" \c 5% $HOME`, true), `a \"b\" \\c 5%% $$HOME`; got != want {
		t.Errorf("command: got %q, want %q", got, want)
	}
	if got, want := unitEscape(`5% $HOME`, false), `5%% $HOME`; got != want {
		t.Errorf("value: got %q, want %q", got, want)
	}
}

// An empty OnXSec= in a timer drop-in resets every trigger, including the
// unit's own OnActiveSec; the sync timer drop-in must only add.
func TestSyncTimerDoesNotReset(t *testing.T) {
	c := SyncTimer(fixture(t)).Content
	if strings.Contains(c, "Sec=\n") || !strings.Contains(c, "OnUnitInactiveSec=10min\n") {
		t.Errorf("sync timer drop-in:\n%s", c)
	}
}
