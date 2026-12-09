package backup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

type fakeSys struct {
	active   map[string]bool
	failCmd  map[string]bool
	calls    []string
	archives []Archive
	failTar  bool
}

func (f *fakeSys) Active(unit string) bool { return f.active[unit] }
func (f *fakeSys) Systemctl(args ...string) error {
	f.calls = append(f.calls, "systemctl "+strings.Join(args, " "))
	return nil
}
func (f *fakeSys) InSandbox(_ context.Context, name, cmd string) error {
	f.calls = append(f.calls, "sandbox "+name+": "+cmd)
	if f.failCmd[name] {
		return errors.New("exit status 3")
	}
	return nil
}
func (f *fakeSys) RotateJournal() error { f.calls = append(f.calls, "rotate"); return nil }
func (f *fakeSys) Archive(_ context.Context, a Archive) error {
	f.calls = append(f.calls, "archive "+filepath.Base(a.Out))
	f.archives = append(f.archives, a)
	if f.failTar {
		return errors.New("tar: exit status 2")
	}
	if a.TarDone != nil {
		a.TarDone()
	}
	return os.WriteFile(a.Out, []byte("age-encrypted"), 0o600)
}

type fakeStore struct{ put []string }

func (s *fakeStore) Put(_ context.Context, object, file string) error {
	if _, err := os.Stat(file); err != nil {
		return err
	}
	s.put = append(s.put, object)
	return nil
}
func (s *fakeStore) Where(object string) string { return "gs://b/" + object }

// box lays out a root with three deployed experiments: notes (writes its
// own snapshot), weather (stopped for the tar) and site (static: no
// running unit), plus a dangling symlink from a removed one.
func box(t *testing.T) (*Backup, *fakeSys, *fakeStore) {
	t.Helper()
	root := t.TempDir()
	write := func(p, s string) {
		p = filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, m := range map[string]string{
		"notes":   "run = \"./notes\"\nbackup = \"./notes --snapshot\"\n",
		"weather": "run = \"./weather\"\n",
		"site":    "static = \"public\"\n",
	} {
		write("var/cache/launch/releases/"+name+"/r1/launch.toml", m)
		os.Symlink("r1", filepath.Join(root, "var/cache/launch/releases", name, "current"))
		write("var/lib/private/launch/"+name+"/data", "x")
	}
	os.MkdirAll(filepath.Join(root, "var/lib/launch"), 0o755)
	for _, n := range []string{"notes", "weather", "site", "gone"} {
		os.Symlink("../private/launch/"+n, filepath.Join(root, "var/lib/launch", n))
	}
	write("etc/gantry/secrets/alert-token", "secret")
	write("etc/machine-id", "abc123\n")
	for _, f := range []string{"system.journal", "user-1000.journal",
		"system@aa-01-01.journal", "system@aa-02-02.journal", "system@bb-03-03.journal~"} {
		write("var/log/journal/abc123/"+f, "j")
	}
	os.MkdirAll(filepath.Join(root, "var/tmp"), 0o755)

	sys := &fakeSys{active: map[string]bool{"launch@notes.service": true, "launch@weather.service": true}}
	store := &fakeStore{}
	locked := 0
	b := &Backup{
		Root: root,
		Host: &hostcfg.Host{Backup: hostcfg.Backup{
			Bucket: "b", AgeRecipient: "age1xyz", Logs: true,
			Paths: []string{"/var/lib/launch", "/var/lib/missing"},
		}},
		Sys: sys, Store: store,
		Lock: func() (func(), error) {
			locked++
			sys.calls = append(sys.calls, "lock")
			return func() { sys.calls = append(sys.calls, "unlock") }, nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 9, 3, 30, 5, 0, time.UTC) },
		Out: &bytes.Buffer{},
	}
	return b, sys, store
}

func TestRun(t *testing.T) {
	b, sys, store := box(t)
	if err := b.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"lock",
		"sandbox notes: ./notes --snapshot",
		"systemctl stop launch@weather.service",
		"archive gantry-20261209-033005.tar.gz.age",
		"systemctl start launch@weather.service",
		"unlock",
		"rotate",
		"archive gantry-logs-20261209-033005.tar.gz.age",
	}
	if !reflect.DeepEqual(sys.calls, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(sys.calls, "\n"), strings.Join(want, "\n"))
	}
	if want := []string{"gantry-20261209-033005.tar.gz.age", "logs/gantry-logs-20261209-033005.tar.gz.age"}; !reflect.DeepEqual(store.put, want) {
		t.Errorf("uploaded %v", store.put)
	}
	data, logs := sys.archives[0], sys.archives[1]
	if !reflect.DeepEqual(data.Members, []string{"etc/gantry/secrets", "var/lib/launch"}) ||
		!reflect.DeepEqual(data.Exclude, []string{"var/lib/launch/gone"}) ||
		!data.Gzip || !data.Dereference || data.Recipient != "age1xyz" {
		t.Errorf("data archive: %+v", data)
	}
	if !reflect.DeepEqual(logs.Members, []string{"system@aa-01-01.journal", "system@aa-02-02.journal", "system@bb-03-03.journal~"}) ||
		!logs.Gzip || logs.Dereference || !strings.HasSuffix(logs.Dir, "var/log/journal/abc123") {
		t.Errorf("logs archive: %+v", logs)
	}
	// Archives are removed once uploaded.
	if left, _ := os.ReadDir(filepath.Join(b.Root, "var/tmp")); len(left) != 0 {
		t.Errorf("left in /var/tmp: %v", left)
	}
}

func TestLogsAreIncremental(t *testing.T) {
	b, sys, store := box(t)
	b.Host.Backup.Paths = nil
	if err := b.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The next night: one file vacuumed by journald, one newly closed.
	dir := filepath.Join(b.Root, "var/log/journal/abc123")
	os.Remove(filepath.Join(dir, "system@aa-01-01.journal"))
	os.WriteFile(filepath.Join(dir, "system@aa-04-04.journal"), nil, 0o640)
	sys.archives, store.put = nil, nil
	b.Now = func() time.Time { return time.Date(2026, 12, 10, 3, 30, 0, 0, time.UTC) }
	if err := b.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sys.archives[len(sys.archives)-1].Members; !reflect.DeepEqual(got, []string{"system@aa-04-04.journal"}) {
		t.Errorf("second night archived %v", got)
	}
	sent, _ := os.ReadFile(filepath.Join(b.Root, SentFile))
	if string(sent) != "system@aa-02-02.journal\nsystem@aa-04-04.journal\nsystem@bb-03-03.journal~\n" {
		t.Errorf("sent list:\n%s", sent)
	}
	// A third night with nothing new uploads no logs archive.
	store.put = nil
	b.Now = func() time.Time { return time.Date(2026, 12, 11, 3, 30, 0, 0, time.UTC) }
	if err := b.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.put) != 1 || strings.HasPrefix(store.put[0], "logs/") {
		t.Errorf("third night uploaded %v", store.put)
	}
}

func TestFailedBackupCommandStopsInstead(t *testing.T) {
	b, sys, store := box(t)
	sys.failCmd = map[string]bool{"notes": true}
	err := b.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "notes: backup command failed (exit status 3); stopped it for the tar instead") {
		t.Fatalf("err = %v", err)
	}
	joined := strings.Join(sys.calls, "\n")
	for _, want := range []string{"systemctl stop launch@notes.service", "systemctl start launch@notes.service"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	// The archive is still made and uploaded: a backup with a stopped
	// experiment beats none.
	if len(store.put) != 2 {
		t.Errorf("uploaded %v", store.put)
	}
}

func TestTarFailureStillRestarts(t *testing.T) {
	b, sys, store := box(t)
	sys.failTar = true
	if err := b.Run(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if !strings.Contains(strings.Join(sys.calls, "\n"), "systemctl start launch@weather.service\nunlock") {
		t.Errorf("weather not restarted before unlocking:\n%s", strings.Join(sys.calls, "\n"))
	}
	if len(store.put) != 0 {
		t.Errorf("uploaded %v", store.put)
	}
	if _, err := os.Stat(filepath.Join(b.Root, SentFile)); err == nil {
		t.Error("sent list written though the logs archive failed")
	}
}

func TestCredentialsFileUnsupported(t *testing.T) {
	b, _, _ := box(t)
	b.Host.Backup.CredentialsFile = "/etc/gantry/secrets/gcs.json"
	if err := b.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "credentials_file") {
		t.Errorf("err = %v", err)
	}
}
