package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/backup"
	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/render"
	"github.com/jasonrdsouza/gantry/launch/internal/restore"
	"github.com/jasonrdsouza/gantry/launch/internal/syncer"
)

// launch restore runs on the laptop, in the OS repo checkout (D82). It
// finds the archive in the bucket named by host.toml, decrypts it with the
// age identity, and streams it over SSH to `sudo launch restore --receive`
// on the box, which puts it in place. gcloud (with Jason's own account:
// the box can't read the bucket), age and ssh do the work; the decrypted
// archive exists only in the pipe.
const restoreUsage = "usage: launch restore <ssh destination> [--archive NAME] [--identity FILE] [--force]"

func cmdRestore(args []string) {
	if len(args) > 0 && args[0] == "--receive" {
		force := len(args) == 2 && args[1] == "--force"
		if len(args) > 2 || (len(args) == 2 && !force) {
			fatal("usage: sudo launch restore --receive [--force] < archive.tar.gz")
		}
		receive(force)
		return
	}

	var dest, archive, identity string
	force := false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--force":
			force = true
		case (a == "--archive" || a == "--identity") && i+1 < len(args):
			if a == "--archive" {
				archive = args[i+1]
			} else {
				identity = args[i+1]
			}
			i++
		case dest == "" && !strings.HasPrefix(a, "-"):
			dest = a
		default:
			fatal(restoreUsage)
		}
	}
	if dest == "" {
		fatal(restoreUsage)
	}
	for _, tool := range []string{"gcloud", "age", "ssh"} {
		if _, err := exec.LookPath(tool); err != nil {
			fatal("restore needs %s on PATH", tool)
		}
	}
	h := repoHost()
	if identity == "" {
		home, _ := os.UserHomeDir()
		identity = filepath.Join(home, ".ssh", "id_age")
	}
	if _, err := os.Stat(identity); err != nil {
		fatal("age identity: %v (pass the private key's file with --identity)", err)
	}
	checkIdentity(identity, h.Backup.AgeRecipient)

	out, err := exec.Command("gcloud", "storage", "ls", fmt.Sprintf("gs://%s/%s-*.tar.gz.age", h.Backup.Bucket, backup.Slug)).Output()
	if err != nil {
		fatal("listing gs://%s: %v (is gcloud signed in to an account that can read it?)", h.Backup.Bucket, err)
	}
	url, err := pickArchive(strings.Fields(string(out)), archive)
	if err != nil {
		fatal("%v", err)
	}
	fmt.Fprintf(os.Stderr, "launch: restoring %s%s to %s\n", filepath.Base(url), archiveAge(url, time.Now()), dest)

	remote := "sudo launch restore --receive"
	if force {
		remote += " --force"
	}
	if err := pipeline(
		exec.Command("gcloud", "storage", "cat", url),
		exec.Command("age", "--decrypt", "--identity", identity),
		exec.Command("ssh", dest, remote),
	); err != nil {
		fatal("restore failed: %v\nNothing is placed unless the whole archive arrives; a failure after that is reported above.", err)
	}
	fmt.Fprintf(os.Stderr, "launch: restored. Next, on the box: launch ls, then scripts/verify-host.sh.\n")
}

// repoHost reads host.toml from the checkout's working tree.
func repoHost() *hostcfg.Host {
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		fatal("run launch restore in the OS repo checkout (it reads host.toml's [backup])")
	}
	return mustLoad([]string{filepath.Join(strings.TrimSpace(string(top)), "host.toml")})
}

// checkIdentity stops early if the key can't decrypt this box's archives.
// age-keygen -y prints a native age identity's public key; for anything
// else (an SSH key, a passphrase-protected file) the check is skipped and
// age itself will say.
func checkIdentity(identity, recipient string) {
	out, err := exec.Command("age-keygen", "-y", identity).Output()
	if err != nil {
		return
	}
	for _, pub := range strings.Fields(string(out)) {
		if pub == recipient {
			return
		}
	}
	fatal("%s is not the key for host.toml's age_recipient (%s): it can't decrypt these archives", identity, recipient)
}

// pickArchive chooses from the bucket listing: the archive named by want
// (a name or gs:// URL), or else the newest. Names carry a UTC time that
// sorts lexically.
func pickArchive(listing []string, want string) (string, error) {
	var urls []string
	for _, u := range listing {
		if strings.HasPrefix(u, "gs://") && strings.HasSuffix(u, ".tar.gz.age") {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return "", errors.New("no data archives in the bucket")
	}
	sort.Strings(urls)
	if want == "" {
		return urls[len(urls)-1], nil
	}
	for _, u := range urls {
		if u == want || filepath.Base(u) == want {
			return u, nil
		}
	}
	return "", fmt.Errorf("no archive %q in the bucket; the newest is %s", want, filepath.Base(urls[len(urls)-1]))
}

// archiveAge is " (taken 5h ago)" from the name's UTC stamp, or "".
func archiveAge(url string, now time.Time) string {
	name := strings.TrimSuffix(filepath.Base(url), ".tar.gz.age")
	t, err := time.Parse("20060102-150405", strings.TrimPrefix(name, backup.Slug+"-"))
	if err != nil {
		return ""
	}
	return fmt.Sprintf(" (taken %s ago)", now.Sub(t).Round(time.Minute))
}

// pipeline runs cmds connected stdout to stdin, the last one's output to
// ours, everyone's stderr to ours, and reports every stage that failed.
// Our copies of the pipes are closed once the commands hold them, so a
// stage that dies ends the stages before it instead of leaving them
// blocked.
func pipeline(cmds ...*exec.Cmd) error {
	var ours []*os.File
	defer func() {
		for _, f := range ours {
			f.Close()
		}
	}()
	for i, c := range cmds {
		c.Stderr = os.Stderr
		if i > 0 {
			r, w, err := os.Pipe()
			if err != nil {
				return err
			}
			cmds[i-1].Stdout, c.Stdin = w, r
			ours = append(ours, r, w)
		}
	}
	cmds[len(cmds)-1].Stdout = os.Stdout
	started := 0
	var err error
	for _, c := range cmds {
		if err = c.Start(); err != nil {
			err = fmt.Errorf("%s: %w", c.Args[0], err)
			break
		}
		started++
	}
	for _, f := range ours {
		f.Close()
	}
	ours = nil
	errs := []error{err}
	for _, c := range cmds[:started] {
		if werr := c.Wait(); werr != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.Args[0], werr))
		}
	}
	return errors.Join(errs...)
}

// receive is the box's half, under sudo: the archive arrives on stdin.
func receive(force bool) {
	needRoot("restore")
	r := &restore.Receiver{
		Root:  "/",
		Host:  mustLoad([]string{imageHostConfig}),
		Sys:   restore.Host{Out: os.Stdout},
		Force: force,
		Lock:  func() (func(), error) { return syncer.Lock(render.CacheDir + "/state") },
		Now:   time.Now,
		Out:   os.Stdout,
	}
	if err := r.Run(os.Stdin); err != nil {
		fatal("restore: %v", err)
	}
}
