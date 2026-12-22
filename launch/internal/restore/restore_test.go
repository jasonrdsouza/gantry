package restore

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

type fakeSys struct {
	active map[string]bool
	calls  []string
	fail   map[string]bool
}

func (f *fakeSys) Active(unit string) bool { return f.active[unit] }
func (f *fakeSys) Systemctl(args ...string) error {
	c := "systemctl " + strings.Join(args, " ")
	f.calls = append(f.calls, c)
	if f.fail[c] {
		return os.ErrPermission
	}
	return nil
}
func (f *fakeSys) Restorecon(paths ...string) error {
	for _, p := range paths {
		f.calls = append(f.calls, "restorecon "+filepath.Base(p))
	}
	return nil
}

type entry struct {
	name, body string
	dir        bool
	typ        byte
}

// archive builds a tar.gz the way backup.go's tar does: relative names,
// directories before their contents, symlinks already dereferenced.
func archive(t *testing.T, es ...entry) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range es {
		h := &tar.Header{Name: e.name, Mode: 0o600, Typeflag: tar.TypeReg, Size: int64(len(e.body))}
		if e.dir {
			h.Typeflag, h.Mode, h.Size = tar.TypeDir, 0o700, 0
		}
		if e.typ != 0 {
			h.Typeflag, h.Linkname, h.Size = e.typ, "/etc/shadow", 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	return &buf
}

func good(t *testing.T) *bytes.Buffer {
	return archive(t,
		entry{name: "etc/gantry/secrets/", dir: true},
		entry{name: "etc/gantry/secrets/caddy.env", body: "HASH=new"},
		entry{name: "etc/gantry/secrets/alert-token", body: "tok"},
		entry{name: "etc/gantry/secrets/notes/", dir: true},
		entry{name: "etc/gantry/secrets/notes/api-key", body: "k"},
		entry{name: "var/lib/launch/", dir: true},
		entry{name: "var/lib/launch/status/", dir: true},
		entry{name: "var/lib/launch/status/history.json", body: "old history"},
		entry{name: "var/lib/launch/notes/", dir: true},
		entry{name: "var/lib/launch/notes/db/", dir: true},
		entry{name: "var/lib/launch/notes/db/notes.sqlite", body: "rows"},
	)
}

func receiver(t *testing.T) (*Receiver, *fakeSys, *bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, hostcfg.SecretsDir), 0o700)
	sys := &fakeSys{active: map[string]bool{}, fail: map[string]bool{}}
	var out bytes.Buffer
	locked := false
	return &Receiver{
		Root: root,
		Host: &hostcfg.Host{Backup: hostcfg.Backup{Paths: []string{"/var/lib/launch"}}},
		Sys:  sys,
		Lock: func() (func(), error) {
			if locked {
				t.Fatal("locked twice")
			}
			locked = true
			return func() { locked = false }, nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 16, 15, 4, 5, 0, time.UTC) },
		Out: &out,
	}, sys, &out
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mode(t *testing.T, p string) os.FileMode {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

// leftovers lists staging paths a run left behind.
func leftovers(t *testing.T, root string) []string {
	var found []string
	filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if strings.Contains(filepath.Base(p), "restore") && !strings.Contains(p, "before-restore") {
			found = append(found, p)
		}
		return nil
	})
	return found
}

func TestFreshBox(t *testing.T) {
	r, sys, out := receiver(t)
	// launch-sync already started status on the fresh box: it made an
	// empty data directory, and is running.
	os.MkdirAll(filepath.Join(r.Root, PrivateLaunch, "status"), 0o755)
	sys.active["launch@status.service"] = true

	if err := r.Run(good(t)); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	sec := filepath.Join(r.Root, hostcfg.SecretsDir)
	if got := read(t, filepath.Join(sec, "caddy.env")); got != "HASH=new" {
		t.Errorf("caddy.env = %q", got)
	}
	if m := mode(t, filepath.Join(sec, "notes/api-key")); m != 0o600 {
		t.Errorf("experiment secret mode %v, want 0600", m)
	}
	if m := mode(t, filepath.Join(sec, "notes")); m != 0o700 {
		t.Errorf("experiment secrets dir mode %v, want 0700", m)
	}
	data := filepath.Join(r.Root, PrivateLaunch)
	if got := read(t, filepath.Join(data, "status/history.json")); got != "old history" {
		t.Errorf("status data = %q", got)
	}
	if got := read(t, filepath.Join(data, "notes/db/notes.sqlite")); got != "rows" {
		t.Errorf("notes data = %q", got)
	}
	if _, err := os.Stat(data + "/status.before-restore-20261216-150405"); err == nil {
		t.Error("an empty data directory was moved aside instead of replaced")
	}
	want := []string{
		"restorecon secrets",
		"restorecon notes",
		"systemctl stop launch@status.service",
		"restorecon status",
		"systemctl start launch@status.service",
		"systemctl restart caddy.service",
		"systemctl restart gantry-secrets-check.service",
	}
	if !reflect.DeepEqual(sys.calls, want) {
		t.Errorf("calls:\n got %q\nwant %q", sys.calls, want)
	}
	if l := leftovers(t, r.Root); len(l) > 0 {
		t.Errorf("staging left behind: %v", l)
	}
	for _, s := range []string{"secret caddy.env: placed", "status: data restored; restarting it", "secrets check: ok"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
}

func TestExistingDataMovedAside(t *testing.T) {
	r, _, out := receiver(t)
	st := filepath.Join(r.Root, PrivateLaunch, "status")
	os.MkdirAll(st, 0o755)
	os.WriteFile(filepath.Join(st, "history.json"), []byte("newer"), 0o644)
	if err := r.Run(good(t)); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	aside := st + ".before-restore-20261216-150405"
	if got := read(t, filepath.Join(aside, "history.json")); got != "newer" {
		t.Errorf("moved-aside data = %q", got)
	}
	if got := read(t, filepath.Join(st, "history.json")); got != "old history" {
		t.Errorf("restored data = %q", got)
	}
	if !strings.Contains(out.String(), "/var/lib/private/launch/status.before-restore-20261216-150405") {
		t.Errorf("output doesn't say where the old data went:\n%s", out)
	}
}

func TestDifferingSecret(t *testing.T) {
	r, sys, out := receiver(t)
	sec := filepath.Join(r.Root, hostcfg.SecretsDir)
	os.WriteFile(filepath.Join(sec, "caddy.env"), []byte("HASH=box"), 0o600)
	os.WriteFile(filepath.Join(sec, "alert-token"), []byte("tok"), 0o600)
	os.WriteFile(filepath.Join(sec, "box-only"), []byte("x"), 0o600)

	err := r.Run(good(t))
	if err == nil || !strings.Contains(err.Error(), "caddy.env") || strings.Contains(err.Error(), "alert-token") {
		t.Fatalf("want a conflict on caddy.env only, got %v", err)
	}
	if got := read(t, filepath.Join(sec, "caddy.env")); got != "HASH=box" {
		t.Errorf("caddy.env changed without --force: %q", got)
	}
	if _, err := os.Stat(filepath.Join(r.Root, PrivateLaunch, "notes")); err == nil {
		t.Error("data was placed despite the conflict")
	}
	if len(sys.calls) != 0 {
		t.Errorf("calls despite the conflict: %q", sys.calls)
	}
	if l := leftovers(t, r.Root); len(l) > 0 {
		t.Errorf("staging left behind: %v", l)
	}

	r.Force = true
	out.Reset()
	if err := r.Run(good(t)); err != nil {
		t.Fatalf("--force: %v\n%s", err, out)
	}
	if got := read(t, filepath.Join(sec, "caddy.env")); got != "HASH=new" {
		t.Errorf("caddy.env with --force = %q", got)
	}
	if got := read(t, filepath.Join(sec, "box-only")); got != "x" {
		t.Error("a secret only the box had was removed")
	}
	for _, s := range []string{"secret caddy.env: replaced", "secret alert-token: unchanged"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
}

// tar writes parent directories too when given a top-level member.
func TestParentDirectoriesAccepted(t *testing.T) {
	r, _, out := receiver(t)
	in := archive(t,
		entry{name: "var/", dir: true},
		entry{name: "var/lib/", dir: true},
		entry{name: "etc/", dir: true},
		entry{name: "etc/gantry/", dir: true},
		entry{name: "var/lib/launch/status/h", body: "x"},
	)
	if err := r.Run(in); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	bad := archive(t, entry{name: "var/lib/launch/status/h", body: "x"}, entry{name: "var/log/", dir: true})
	r2, _, _ := receiver(t)
	if err := r2.Run(bad); err == nil {
		t.Error("a directory that isn't a parent of an allowed path was accepted")
	}
}

func TestUnchangedSecretsDontRestartCaddy(t *testing.T) {
	r, sys, _ := receiver(t)
	in := archive(t,
		entry{name: "etc/gantry/secrets/alert-token", body: "tok"},
		entry{name: "var/lib/launch/status/h", body: "x"},
	)
	os.WriteFile(filepath.Join(r.Root, hostcfg.SecretsDir, "alert-token"), []byte("tok"), 0o600)
	if err := r.Run(in); err != nil {
		t.Fatal(err)
	}
	for _, c := range sys.calls {
		if strings.Contains(c, "caddy") {
			t.Errorf("restarted caddy with no secret changed: %q", sys.calls)
		}
	}
}

func TestBadArchivesChangeNothing(t *testing.T) {
	for name, in := range map[string]func(t *testing.T) *bytes.Buffer{
		"traversal": func(t *testing.T) *bytes.Buffer {
			return archive(t, entry{name: "var/lib/launch/status/h", body: "x"}, entry{name: "var/lib/launch/../../../etc/passwd", body: "x"})
		},
		"absolute": func(t *testing.T) *bytes.Buffer {
			return archive(t, entry{name: "/etc/gantry/secrets/caddy.env", body: "x"})
		},
		"outside": func(t *testing.T) *bytes.Buffer {
			return archive(t, entry{name: "var/lib/launch/status/h", body: "x"}, entry{name: "etc/sudoers.d/x", body: "x"})
		},
		"link outside": func(t *testing.T) *bytes.Buffer {
			return archive(t, entry{name: "var/lib/launch/status/h", body: "x"}, entry{name: "etc/sudoers.d/x", typ: tar.TypeSymlink})
		},
		"truncated": func(t *testing.T) *bytes.Buffer {
			b := good(t)
			return bytes.NewBuffer(b.Bytes()[:b.Len()/2])
		},
		"not gzip": func(t *testing.T) *bytes.Buffer {
			return bytes.NewBufferString("age-encryption.org/v1\n")
		},
		"empty": func(t *testing.T) *bytes.Buffer { return archive(t) },
	} {
		t.Run(name, func(t *testing.T) {
			r, sys, _ := receiver(t)
			if err := r.Run(in(t)); err == nil {
				t.Fatal("accepted")
			}
			if len(sys.calls) != 0 {
				t.Errorf("calls: %q", sys.calls)
			}
			ents, _ := os.ReadDir(filepath.Join(r.Root, hostcfg.SecretsDir))
			if len(ents) != 0 {
				t.Errorf("secrets placed: %v", ents)
			}
			if _, err := os.Stat(filepath.Join(r.Root, PrivateLaunch, "status")); err == nil {
				t.Error("data placed")
			}
			if l := leftovers(t, r.Root); len(l) > 0 {
				t.Errorf("staging left behind: %v", l)
			}
		})
	}
}

// One experiment's links and special files don't stop the rest from being
// restored, and are never placed (D101).
func TestLinksAndSpecialFilesSkipped(t *testing.T) {
	r, _, out := receiver(t)
	es := []entry{
		{name: "etc/gantry/secrets/linked", typ: tar.TypeSymlink},
		{name: "var/lib/launch/linked", typ: tar.TypeSymlink}, // a whole entry
		{name: "var/lib/launch/status/./", dir: true},         // as backup names them
		{name: "var/lib/launch/status/./h", body: "x"},
		{name: "var/lib/launch/status/./hard", typ: tar.TypeLink},
		{name: "var/lib/launch/status/./pipe", typ: tar.TypeFifo},
		{name: "var/lib/launch/notes/n", body: "y"},
	}
	for i := 0; i < maxSkippedShown; i++ {
		es = append(es, entry{name: "var/lib/launch/status/./link" + strings.Repeat("x", i), typ: tar.TypeSymlink})
	}
	// Written through the skipped link: lands in the experiment's own data.
	es = append(es, entry{name: "var/lib/launch/status/./link/file", body: "z"})
	if err := r.Run(archive(t, es...)); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	data := filepath.Join(r.Root, PrivateLaunch)
	for p, want := range map[string]string{"status/h": "x", "status/link/file": "z", "notes/n": "y"} {
		if got := read(t, filepath.Join(data, p)); got != want {
			t.Errorf("%s = %q, want %q", p, got, want)
		}
	}
	filepath.Walk(r.Root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && !info.Mode().IsRegular() {
			t.Errorf("placed a special file: %s", p)
		}
		return nil
	})
	for _, s := range []string{`skipped "var/lib/launch/status/pipe"`, `skipped "etc/gantry/secrets/linked"`, "skipped 4 more"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if l := leftovers(t, r.Root); len(l) > 0 {
		t.Errorf("staging left behind: %v", l)
	}
}

func TestFailedSecretsCheckIsReported(t *testing.T) {
	r, sys, _ := receiver(t)
	sys.fail["systemctl restart gantry-secrets-check.service"] = true
	err := r.Run(good(t))
	if err == nil || !strings.Contains(err.Error(), "secrets check failed") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.Root, PrivateLaunch, "notes/db/notes.sqlite")); err != nil {
		t.Error("data not restored when only the check failed")
	}
}

func TestCheckReport(t *testing.T) {
	r, _, _ := receiver(t)
	os.MkdirAll(filepath.Join(r.Root, "usr/lib"), 0o755)
	os.WriteFile(filepath.Join(r.Root, "usr/lib/os-release"), []byte("NAME=\"Gantry\"\nIMAGE_VERSION=20261216.abc1234\n"), 0o644)
	sec := filepath.Join(r.Root, hostcfg.SecretsDir)
	os.MkdirAll(filepath.Join(sec, "notes"), 0o700)
	os.WriteFile(filepath.Join(sec, "caddy.env"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(sec, "notes/key"), []byte("x"), 0o600)
	data := filepath.Join(r.Root, PrivateLaunch)
	os.MkdirAll(filepath.Join(data, "empty"), 0o755)
	os.MkdirAll(filepath.Join(data, "status"), 0o755)
	os.WriteFile(filepath.Join(data, "status/h"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(data, "status.before-restore-20261216-150405"), 0o755)
	os.WriteFile(filepath.Join(data, "status.before-restore-20261216-150405/h"), []byte("x"), 0o644)

	rep := Check(r.Root, "dsouza-lab")
	want := Report{Hostname: "dsouza-lab", Image: "20261216.abc1234", Secrets: 2, Data: []string{"status"}}
	if !reflect.DeepEqual(rep, want) {
		t.Fatalf("got %+v, want %+v", rep, want)
	}
	back, err := ParseReport(rep.String())
	if err != nil || !reflect.DeepEqual(back, want) {
		t.Errorf("round trip: %+v, %v", back, err)
	}
	if empty, err := ParseReport(Check(t.TempDir(), "h").String()); err != nil || empty.Data != nil || empty.Secrets != 0 {
		t.Errorf("empty box: %+v, %v", empty, err)
	}
	if _, err := ParseReport("bash: launch: command not found\n"); err == nil {
		t.Error("accepted garbage")
	}
}
