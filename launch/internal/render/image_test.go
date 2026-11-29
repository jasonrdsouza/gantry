package render

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

var update = flag.Bool("update", false, "rewrite golden files in testdata/image/")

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
