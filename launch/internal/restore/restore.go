// Package restore is the box's half of `launch restore` (D82): it reads a
// decrypted backup archive (a tar.gz, as backup.go writes it) from stdin
// and puts its contents back. The laptop's half downloads and decrypts the
// archive and pipes it here over SSH, so the age key never reaches the box
// and nothing decrypted is written on the laptop.
//
// The archive holds two kinds of thing:
//   - secrets, under /etc/gantry/secrets: merged into the box's directory
//     file by file. A secret the box already has with different contents
//     is a conflict, which --force overwrites.
//   - each [backup] path's entries: for /var/lib/launch, one directory per
//     experiment, placed in /var/lib/private/launch/<name> (DynamicUser's
//     real location; systemd links /var/lib/launch/<name> to it and gives
//     the files to the experiment's user when it starts). Existing data is
//     moved aside to <name>.before-restore-<time>, never deleted.
//
// Nothing is placed until the whole archive has been read and checked:
// every entry is written to a staging path next to its destination (same
// filesystem and mount, so the final step is a rename), and a bad entry or
// a broken stream leaves the box as it was.
package restore

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

const (
	// LaunchData is where experiments' data appears (systemd's symlinks);
	// PrivateLaunch is where it really lives (DynamicUser).
	LaunchData    = "/var/lib/launch"
	PrivateLaunch = "/var/lib/private/launch"
	secretsStage  = "/etc/gantry/.secrets-restore"
	// maxSkippedShown caps the skipped entries named one by one.
	maxSkippedShown = 20
)

// System is what a restore does to the host besides writing files. Tests
// use a fake.
type System interface {
	Active(unit string) bool
	Systemctl(args ...string) error
	Restorecon(paths ...string) error
}

type Receiver struct {
	Root  string // "/" on the box; tests use a temporary directory
	Host  *hostcfg.Host
	Sys   System
	Force bool // overwrite secrets that differ from the archive's
	// Lock takes launch's lock, so launch-sync can't start or swap an
	// experiment while its data is replaced.
	Lock func() (unlock func(), err error)
	Now  func() time.Time
	Out  io.Writer
}

// item is one thing placed by a rename: an experiment's data directory
// (or another [backup] path's entry). Secrets are placed per file instead.
type item struct {
	name   string // the entry under its [backup] path, e.g. "status"
	unit   string // launch@<name>.service, for /var/lib/launch entries
	target string // absolute, under Root
	stage  string
}

func (r *Receiver) p(abs string) string { return filepath.Join(r.Root, abs) }

func (r *Receiver) logf(format string, a ...any) { fmt.Fprintf(r.Out, format+"\n", a...) }

// Run reads the archive from in and restores it.
func (r *Receiver) Run(in io.Reader) (err error) {
	unlock, err := r.Lock()
	if err != nil {
		return fmt.Errorf("launch lock: %w", err)
	}
	defer unlock()

	items := map[string]*item{}
	var secrets []string // relative to the secrets directory
	defer func() {
		os.RemoveAll(r.p(secretsStage))
		if err != nil {
			for _, it := range items {
				os.RemoveAll(it.stage)
			}
		}
	}()
	if err := os.RemoveAll(r.p(secretsStage)); err != nil {
		return err
	}
	if secrets, err = r.read(in, items); err != nil {
		return err
	}
	if len(secrets) == 0 && len(items) == 0 {
		return errors.New("the archive is empty")
	}

	// Secrets first, all or nothing: a differing secret stops the restore
	// before anything moves.
	var differ []string
	for _, rel := range secrets {
		old, err := os.ReadFile(filepath.Join(r.p(hostcfg.SecretsDir), rel))
		if err != nil {
			continue // not on the box yet
		}
		if nu, _ := os.ReadFile(filepath.Join(r.p(secretsStage), rel)); !bytes.Equal(old, nu) {
			differ = append(differ, rel)
		}
	}
	if len(differ) > 0 && !r.Force {
		return fmt.Errorf("these secrets on the box differ from the archive's: %s\n"+
			"(restore with --force to replace them with the archive's)", strings.Join(differ, ", "))
	}
	changed, err := r.placeSecrets(secrets)
	if err != nil {
		return fmt.Errorf("secrets: %w", err)
	}

	names := make([]string, 0, len(items))
	for n := range items {
		names = append(names, n)
	}
	sort.Strings(names)
	var errs []error
	for _, n := range names {
		if err := r.placeItem(items[n]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", n, err))
		}
	}

	if changed > 0 {
		r.logf("secrets changed: restarting caddy and the secrets check")
		if err := r.Sys.Systemctl("restart", "caddy.service"); err != nil {
			errs = append(errs, fmt.Errorf("restart caddy: %v", err))
		}
		if err := r.Sys.Systemctl("restart", "gantry-secrets-check.service"); err != nil {
			errs = append(errs, fmt.Errorf("the secrets check failed (journalctl -u gantry-secrets-check): %v", err))
		} else {
			r.logf("secrets check: ok")
		}
	}
	return errors.Join(errs...)
}

// read writes every entry to its staging path and returns the secrets it
// staged. Entries outside the secrets directory and the [backup] paths are
// refused; links and special files inside them are skipped.
func (r *Receiver) read(in io.Reader, items map[string]*item) ([]string, error) {
	gz, err := gzip.NewReader(in)
	if err != nil {
		return nil, fmt.Errorf("not a gzip stream (wrong key, or not a gantry data archive?): %w", err)
	}
	secretsRoot := strings.Trim(hostcfg.SecretsDir, "/")
	var roots []string
	for _, p := range r.Host.Backup.Paths {
		roots = append(roots, strings.Trim(filepath.Clean(p), "/"))
	}
	var secrets, skipped []string
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading the archive: %w", err)
		}
		name := strings.TrimSuffix(path.Clean(strings.TrimPrefix(h.Name, "./")), "/")
		if !filepath.IsLocal(name) {
			return nil, fmt.Errorf("archive entry %q is not a relative path inside the archive", h.Name)
		}
		// Links and special files are never placed (D101). They're skipped
		// and reported rather than refused, so one experiment's can't keep
		// everything else from being restored.
		special := h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg

		if h.Typeflag == tar.TypeDir && ancestor(name, append([]string{secretsRoot}, roots...)) {
			continue // a parent like var/ or var/lib/: nothing to place
		}
		var dst string
		switch rel, ok := under(name, secretsRoot); {
		case ok:
			if rel == "" {
				continue
			}
			if special {
				skipped = append(skipped, name)
				continue
			}
			dst = filepath.Join(r.p(secretsStage), rel)
			if h.Typeflag == tar.TypeReg {
				secrets = append(secrets, rel)
			}
		default:
			root, rel := "", ""
			for _, ro := range roots {
				if x, ok := under(name, ro); ok {
					root, rel = ro, x
					break
				}
			}
			if root == "" {
				return nil, fmt.Errorf("archive entry %q is outside the secrets directory and [backup] paths", h.Name)
			}
			if rel == "" {
				continue // the [backup] path itself
			}
			if special {
				skipped = append(skipped, name)
				continue
			}
			first, rest, _ := strings.Cut(rel, "/")
			it := items[root+"/"+first]
			if it == nil {
				it = r.newItem(root, first)
				if err := os.RemoveAll(it.stage); err != nil {
					return nil, err
				}
				if err := os.MkdirAll(filepath.Dir(it.stage), 0o700); err != nil {
					return nil, err
				}
				items[root+"/"+first] = it
			}
			dst = filepath.Join(it.stage, rest)
		}
		if err := write(dst, h, tr); err != nil {
			return nil, err
		}
	}
	for i, n := range skipped {
		if i == maxSkippedShown {
			r.logf("skipped %d more links or special files", len(skipped)-i)
			break
		}
		r.logf("skipped %q: a link or special file, which restore doesn't place", n)
	}
	sort.Strings(secrets)
	return secrets, nil
}

// under reports whether name is root or inside it, and the rest of name.
func under(name, root string) (string, bool) {
	if name == root {
		return "", true
	}
	if rest, ok := strings.CutPrefix(name, root+"/"); ok {
		return rest, true
	}
	return "", false
}

// ancestor reports whether dir is a parent of one of roots.
func ancestor(dir string, roots []string) bool {
	for _, r := range roots {
		if strings.HasPrefix(r, dir+"/") {
			return true
		}
	}
	return false
}

func (r *Receiver) newItem(root, name string) *item {
	it := &item{name: name}
	parent := r.p("/" + root)
	if "/"+root == LaunchData {
		parent = r.p(PrivateLaunch)
		it.unit = "launch@" + name + ".service"
	}
	it.target = filepath.Join(parent, name)
	it.stage = filepath.Join(parent, ".restore-"+name)
	return it
}

func write(dst string, h *tar.Header, src io.Reader) error {
	mode := fs.FileMode(h.Mode) & 0o777
	if h.Typeflag == tar.TypeDir {
		if err := os.MkdirAll(dst, 0o700); err != nil {
			return err
		}
		return os.Chmod(dst, mode|0o700) // root must be able to finish writing it
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, src); err != nil {
		f.Close()
		return fmt.Errorf("writing %s: %w", dst, err)
	}
	return f.Close()
}

// placeSecrets moves each staged secret into the secrets directory,
// root-only (directories 0700, files 0600), and relabels it. It returns
// how many were new or different.
func (r *Receiver) placeSecrets(secrets []string) (int, error) {
	dir := r.p(hostcfg.SecretsDir)
	changed := 0
	for _, rel := range secrets {
		src, dst := filepath.Join(r.p(secretsStage), rel), filepath.Join(dir, rel)
		old, oerr := os.ReadFile(dst)
		nu, err := os.ReadFile(src)
		if err != nil {
			return changed, err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return changed, err
		}
		if err := os.Chmod(src, 0o600); err != nil {
			return changed, err
		}
		if err := os.Rename(src, dst); err != nil {
			return changed, err
		}
		switch {
		case oerr != nil:
			r.logf("secret %s: placed", rel)
			changed++
		case !bytes.Equal(old, nu):
			r.logf("secret %s: replaced (--force)", rel)
			changed++
		default:
			r.logf("secret %s: unchanged", rel)
		}
	}
	if len(secrets) > 0 {
		if err := r.Sys.Restorecon(dir); err != nil {
			return changed, fmt.Errorf("restorecon: %w", err)
		}
	}
	return changed, nil
}

// placeItem swaps one experiment's data in, with the experiment stopped.
func (r *Receiver) placeItem(it *item) (err error) {
	running := it.unit != "" && r.Sys.Active(it.unit)
	if running {
		if err := r.Sys.Systemctl("stop", it.unit); err != nil {
			return fmt.Errorf("stop %s: %v", it.unit, err)
		}
		defer func() {
			if serr := r.Sys.Systemctl("start", it.unit); serr != nil {
				err = errors.Join(err, fmt.Errorf("start %s: %v", it.unit, serr))
			}
		}()
	}
	aside := ""
	if empty, err := isEmptyDir(it.target); err == nil && empty {
		if err := os.Remove(it.target); err != nil {
			return err
		}
	} else if err == nil || !errors.Is(err, fs.ErrNotExist) {
		aside = fmt.Sprintf("%s.before-restore-%s", it.target, r.Now().UTC().Format("20060102-150405"))
		if err := os.Rename(it.target, aside); err != nil {
			return fmt.Errorf("moving the existing data aside: %w", err)
		}
	}
	if err := os.Rename(it.stage, it.target); err != nil {
		if aside != "" {
			os.Rename(aside, it.target)
		}
		return err
	}
	if err := r.Sys.Restorecon(it.target); err != nil {
		return fmt.Errorf("restorecon: %w", err)
	}
	msg := it.name + ": data restored"
	if aside != "" {
		msg += "; the box's previous data is in /" + strings.TrimPrefix(strings.TrimPrefix(aside, r.Root), "/")
	}
	if running {
		msg += "; restarting it"
	}
	r.logf("%s", msg)
	return nil
}

// isEmptyDir: true for an empty directory, false for anything else that
// exists, and an error if it doesn't exist.
func isEmptyDir(p string) (bool, error) {
	st, err := os.Lstat(p)
	if err != nil {
		return false, err
	}
	if !st.IsDir() {
		return false, nil
	}
	ents, err := os.ReadDir(p)
	return err == nil && len(ents) == 0, nil
}

// Report is what `launch restore --check` tells the laptop before anything
// is decrypted: which box this is, and what a restore would touch.
type Report struct {
	Hostname string
	Image    string   // os-release IMAGE_VERSION
	Secrets  int      // files under the secrets directory
	Data     []string // experiments with data on the box (it would be moved aside)
}

// Check builds the report. It only reads.
func Check(root, hostname string) Report {
	rep := Report{Hostname: hostname}
	if b, err := os.ReadFile(filepath.Join(root, "/usr/lib/os-release")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "IMAGE_VERSION="); ok {
				rep.Image = strings.Trim(v, `"`)
			}
		}
	}
	filepath.WalkDir(filepath.Join(root, hostcfg.SecretsDir), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			rep.Secrets++
		}
		return nil
	})
	ents, _ := os.ReadDir(filepath.Join(root, PrivateLaunch))
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.Contains(e.Name(), ".before-restore-") {
			continue
		}
		if empty, err := isEmptyDir(filepath.Join(root, PrivateLaunch, e.Name())); err == nil && !empty {
			rep.Data = append(rep.Data, e.Name())
		}
	}
	return rep
}

// String is the wire format: one key=value a line.
func (r Report) String() string {
	return fmt.Sprintf("hostname=%s\nimage=%s\nsecrets=%d\ndata=%s\n", r.Hostname, r.Image, r.Secrets, strings.Join(r.Data, ","))
}

// ParseReport reads String's output.
func ParseReport(s string) (Report, error) {
	var r Report
	seen := map[string]bool{}
	for _, l := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if !ok {
			continue
		}
		seen[k] = true
		switch k {
		case "hostname":
			r.Hostname = v
		case "image":
			r.Image = v
		case "secrets":
			fmt.Sscan(v, &r.Secrets)
		case "data":
			if v != "" {
				r.Data = strings.Split(v, ",")
			}
		}
	}
	if !seen["hostname"] || !seen["data"] {
		return r, fmt.Errorf("not a restore check report:\n%s", s)
	}
	return r, nil
}
