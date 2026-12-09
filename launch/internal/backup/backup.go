// Package backup writes the nightly backups (spec: Backups): one
// age-encrypted tar.gz of everything that can't be rebuilt, plus an
// incremental archive of the journal files closed since the last run. Both
// go to a Cloud Storage bucket the box can write to but never read.
//
// The work is tar, age and an HTTP upload; this package decides what goes
// in, keeps experiments consistent while tar reads their data, and
// remembers which journal files are already uploaded. The box holds only
// the age public key.
package backup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/manifest"
	"github.com/jasonrdsouza/gantry/launch/internal/render"
)

// Slug prefixes every object, so the bucket's lifecycle rules (gantry-
// after 30 days, logs/ after 365) apply.
const Slug = "gantry"

const (
	JournalDir = "/var/log/journal"
	// SentFile lists the journal files already uploaded, one name a line.
	SentFile = "/var/lib/gantry/backup/logs-sent"
	// WorkDir holds each archive until it's uploaded. It's on disk, not
	// tmpfs: the first logs archive can be hundreds of MB.
	WorkDir = "/var/tmp"
)

// System is what a backup does to the host besides reading files. The
// real one runs systemctl, systemd-run, journalctl, tar and age; tests use
// a fake.
type System interface {
	Active(unit string) bool
	Systemctl(args ...string) error
	// InSandbox runs cmd with sh -c in the experiment's own sandbox, the
	// way `launch shell` does, and waits for it.
	InSandbox(ctx context.Context, name, cmd string) error
	// RotateJournal closes the active journal files (journalctl --rotate).
	RotateJournal() error
	Archive(ctx context.Context, a Archive) error
}

// Archive is one tar | age pipeline.
type Archive struct {
	Dir         string   // tar --directory
	Members     []string // relative to Dir
	Exclude     []string // relative to Dir, exact names
	Gzip        bool
	Dereference bool
	Recipient   string // age public key
	Out         string
	// TarDone, if set, is called once tar has read everything, before age
	// finishes: experiments stopped for the tar restart then.
	TarDone func()
}

// Store uploads a finished archive.
type Store interface {
	Put(ctx context.Context, object, file string) error
	Where(object string) string
}

type Backup struct {
	Root  string // "/" on the box; tests use a temporary directory
	Host  *hostcfg.Host
	Sys   System
	Store Store
	// Lock takes launch's lock, so launch-sync can't start, stop or swap
	// an experiment while its data is being archived.
	Lock func() (unlock func(), err error)
	Now  func() time.Time
	Out  io.Writer
}

func (b *Backup) p(abs string) string { return filepath.Join(b.Root, abs) }

func (b *Backup) logf(format string, a ...any) { fmt.Fprintf(b.Out, format+"\n", a...) }

// Run makes tonight's data archive and, with [backup] logs, the logs
// archive. A failure in one doesn't skip the other; any failure fails the
// run, so backup.service fails and alerts.
func (b *Backup) Run(ctx context.Context) error {
	if b.Host.Backup.CredentialsFile != "" {
		// Only the GCP metadata server is wired up; a key file is for the
		// home box (spec: Backups > Retention).
		return fmt.Errorf("[backup] credentials_file is set, but only the VM's attached service account is supported so far")
	}
	stamp := b.Now().UTC().Format("20060102-150405")
	var errs []error
	if err := b.data(ctx, stamp); err != nil {
		errs = append(errs, fmt.Errorf("data backup: %w", err))
	}
	if b.Host.Backup.Logs {
		if err := b.logs(ctx, stamp); err != nil {
			errs = append(errs, fmt.Errorf("logs backup: %w", err))
		}
	}
	return errors.Join(errs...)
}

// data archives the secrets and [backup] paths. Each running experiment
// either writes its own snapshot first (its launch.toml backup command)
// or is stopped while tar reads its data, and started again as soon as
// tar is done.
func (b *Backup) data(ctx context.Context, stamp string) (err error) {
	unlock, err := b.Lock()
	if err != nil {
		return fmt.Errorf("launch lock: %w", err)
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()

	var errs []error
	var stop []string
	for _, name := range b.deployed() {
		unit := "launch@" + name + ".service"
		if !b.Sys.Active(unit) {
			continue // static, or down: nothing is writing its data
		}
		m, err := b.manifest(name)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %v; stopping it for the tar instead", name, err))
		} else if m.Backup != "" {
			b.logf("%s: running its backup command", name)
			if err := b.Sys.InSandbox(ctx, name, m.Backup); err != nil {
				errs = append(errs, fmt.Errorf("%s: backup command failed (%v); stopped it for the tar instead", name, err))
			} else {
				continue
			}
		}
		stop = append(stop, name)
	}

	restarted := false
	restart := func() {
		if restarted {
			return
		}
		restarted = true
		for _, name := range stop {
			if err := b.Sys.Systemctl("start", "launch@"+name+".service"); err != nil {
				errs = append(errs, fmt.Errorf("%s: start after the tar: %v", name, err))
			}
		}
		if len(stop) > 0 {
			b.logf("started again: %s", strings.Join(stop, ", "))
		}
	}
	defer func() {
		restart()
		err = errors.Join(append([]error{err}, errs...)...)
	}()
	for _, name := range stop {
		b.logf("%s: stopping it while tar reads its data", name)
		if err := b.Sys.Systemctl("stop", "launch@"+name+".service"); err != nil {
			errs = append(errs, fmt.Errorf("%s: stop: %v", name, err))
		}
	}

	members, exclude := b.dataMembers()
	if len(members) == 0 {
		return fmt.Errorf("nothing to back up: none of the paths exist")
	}
	object := fmt.Sprintf("%s-%s.tar.gz.age", Slug, stamp)
	out := filepath.Join(b.p(WorkDir), object)
	defer os.Remove(out)
	err = b.Sys.Archive(ctx, Archive{
		Dir: b.p("/"), Members: members, Exclude: exclude, Gzip: true, Dereference: true,
		Recipient: b.Host.Backup.AgeRecipient, Out: out, TarDone: restart,
	})
	restart()
	unlock()
	unlock = nil
	if err != nil {
		return err
	}
	return b.upload(ctx, object, out)
}

func (b *Backup) manifest(name string) (*manifest.Manifest, error) {
	data, err := os.ReadFile(b.p(filepath.Join(render.ReleasesDir, name, "current", manifest.File)))
	if err != nil {
		return nil, err
	}
	return manifest.Parse(data)
}

// deployed lists experiments with a current release.
func (b *Backup) deployed() []string {
	dirs, _ := os.ReadDir(b.p(render.ReleasesDir))
	var names []string
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(b.p(render.ReleasesDir), d.Name(), "current")); err == nil {
			names = append(names, d.Name())
		}
	}
	return names
}

// dataMembers is the secrets directory plus [backup] paths, relative to
// the root, skipping any that don't exist. tar follows symlinks
// (DynamicUser makes each /var/lib/launch/<name> one), so a dangling one
// directly under a path, left by a removed experiment, is excluded rather
// than failing the archive.
func (b *Backup) dataMembers() (members, exclude []string) {
	seen := map[string]bool{}
	for _, abs := range append([]string{strings.TrimSuffix(hostcfg.SecretsDir, "/")}, b.Host.Backup.Paths...) {
		rel := strings.TrimPrefix(filepath.Clean(abs), "/")
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if _, err := os.Stat(b.p(abs)); err != nil {
			b.logf("skipping %s: %v", abs, err)
			continue
		}
		members = append(members, rel)
		entries, _ := os.ReadDir(b.p(abs))
		for _, e := range entries {
			if e.Type()&os.ModeSymlink == 0 {
				continue
			}
			if _, err := os.Stat(filepath.Join(b.p(abs), e.Name())); err != nil {
				b.logf("skipping %s/%s: dangling symlink", abs, e.Name())
				exclude = append(exclude, rel+"/"+e.Name())
			}
		}
	}
	return members, exclude
}

// logs archives the journal files closed since the last backup. Rotating
// first closes the active ones, so every file archived is complete and
// never changes again; tonight's archive plus all earlier ones, untarred
// into one directory, are the whole history for journalctl --directory.
func (b *Backup) logs(ctx context.Context, stamp string) error {
	id, err := os.ReadFile(b.p("/etc/machine-id"))
	if err != nil {
		return err
	}
	dir := filepath.Join(b.p(JournalDir), strings.TrimSpace(string(id)))
	if err := b.Sys.RotateJournal(); err != nil {
		return fmt.Errorf("journalctl --rotate: %w", err)
	}
	closed, err := closedJournals(dir)
	if err != nil {
		return err
	}
	sent, err := readLines(b.p(SentFile))
	if err != nil {
		return err
	}
	var fresh []string
	for _, f := range closed {
		if !sent[f] {
			fresh = append(fresh, f)
		}
	}
	if len(fresh) == 0 {
		b.logf("logs: no journal files closed since the last backup")
		return nil
	}
	object := fmt.Sprintf("logs/%s-logs-%s.tar.gz.age", Slug, stamp)
	out := filepath.Join(b.p(WorkDir), filepath.Base(object))
	defer os.Remove(out)
	b.logf("logs: %d journal files closed since the last backup", len(fresh))
	// gzip: journald preallocates its files, and their contents compress
	// about 4x, so this cuts each night's archive well down (D62).
	if err := b.Sys.Archive(ctx, Archive{Dir: dir, Members: fresh, Gzip: true, Recipient: b.Host.Backup.AgeRecipient, Out: out}); err != nil {
		return err
	}
	if err := b.upload(ctx, object, out); err != nil {
		return err
	}
	// Remember what's uploaded, forgetting files journald has since
	// deleted, so the list stays as small as the journal.
	return writeLines(b.p(SentFile), closed)
}

func (b *Backup) upload(ctx context.Context, object, file string) error {
	st, err := os.Stat(file)
	if err != nil {
		return err
	}
	start := time.Now()
	if err := b.Store.Put(ctx, object, file); err != nil {
		return fmt.Errorf("upload %s: %w", object, err)
	}
	b.logf("uploaded %s (%s, %s)", b.Store.Where(object), size(st.Size()), time.Since(start).Round(100*time.Millisecond))
	return nil
}

// closedJournals lists the journal files journald will never write again:
// archived ones (<name>@<ids>.journal) and ones it set aside after an
// unclean shutdown (.journal~). The active files have no @.
func closedJournals(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if e.Type().IsRegular() && strings.Contains(n, "@") &&
			(strings.HasSuffix(n, ".journal") || strings.HasSuffix(n, ".journal~")) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

func readLines(file string) (map[string]bool, error) {
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	set := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			set[l] = true
		}
	}
	return set, sc.Err()
}

func writeLines(file string, lines []string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
