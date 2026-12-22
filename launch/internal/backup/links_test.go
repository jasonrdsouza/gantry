package backup

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/restore"
)

// A backup made by the real tar, restored: nothing an experiment links to
// gets in, and its links don't stop the restore (D101).
func TestLinksRoundTrip(t *testing.T) {
	if v, _ := exec.Command("tar", "--version").Output(); !strings.Contains(string(v), "GNU tar") {
		t.Skip("needs GNU tar, as on the box and in the image build")
	}
	b, _, _ := box(t)
	data := filepath.Join(b.Root, "var/lib/private/launch")
	for link, target := range map[string]string{
		"notes/secret":   filepath.Join(b.Root, "etc/gantry/secrets/alert-token"),
		"notes/theirs":   "../weather",
		"notes/root":     "/",
		"notes/zero":     "/dev/zero",
		"notes/dangling": "nowhere",
	} {
		if err := os.Symlink(target, filepath.Join(data, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(data, "notes/data"), filepath.Join(data, "notes/hard")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(data, "notes/pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgz, err := exec.Command("tar", tarArgs(Archive{Dir: b.Root, Members: b.dataMembers(), Gzip: true})...).Output()
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	r := &restore.Receiver{
		Root: t.TempDir(), Host: &hostcfg.Host{Backup: b.Host.Backup}, Sys: restoreSys{},
		Lock: func() (func(), error) { return func() {}, nil }, Now: b.Now, Out: &out,
	}
	if err := r.Run(bytes.NewReader(tgz)); err != nil {
		t.Fatalf("restore: %v\n%s", err, &out)
	}
	restored := filepath.Join(r.Root, "var/lib/private/launch")
	for _, f := range []string{"notes/data", "notes/hard", "weather/data", "site/data"} {
		if got, err := os.ReadFile(filepath.Join(restored, f)); err != nil || string(got) != "x" {
			t.Errorf("%s = %q, %v", f, got, err)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(restored, "notes"))
	if len(ents) != 2 { // data, hard
		t.Errorf("notes restored with %v", ents)
	}
	if got, _ := os.ReadFile(filepath.Join(r.Root, "etc/gantry/secrets/alert-token")); string(got) != "secret" {
		t.Errorf("secret = %q", got)
	}
}

type restoreSys struct{}

func (restoreSys) Active(string) bool         { return false }
func (restoreSys) Systemctl(...string) error  { return nil }
func (restoreSys) Restorecon(...string) error { return nil }

// A symlink directly in a [backup] path is followed only into systemd's
// own directory, which experiments can't write to.
func TestOnlySystemdsLinksFollowed(t *testing.T) {
	b, _, _ := box(t)
	if err := os.Symlink("/etc", filepath.Join(b.Root, "var/lib/launch/etc")); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(b.dataMembers(), " ")
	if !strings.Contains(got, "var/lib/launch/etc") || strings.Contains(got, "var/lib/launch/etc/.") {
		t.Errorf("members: %s", got)
	}
}

func TestLinkedSecretFailsTheBackup(t *testing.T) {
	b, _, store := box(t)
	if err := os.Symlink("alert-token", filepath.Join(b.Root, "etc/gantry/secrets/linked")); err != nil {
		t.Fatal(err)
	}
	err := b.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "linked") {
		t.Errorf("not reported: %v", err)
	}
	if len(store.put) != 2 {
		t.Errorf("the archives should still upload: %v", store.put)
	}
}
