package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Host is the real System: the standard commands, output to Out (the
// journal, under gantry-backup.service).
type Host struct {
	Out io.Writer
}

func (h Host) run(name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Stdout, c.Stderr = h.Out, h.Out
	return c.Run()
}

func (h Host) Active(unit string) bool {
	// list-units, not is-active: is-active loads the unit, and a static
	// experiment's launch@ unit has no ExecStart (D78), so loading it logs
	// "Service has no ExecStart=... Refusing" at error level. list-units
	// only reports units already loaded, and a unit that isn't loaded
	// isn't running.
	out, err := exec.Command("systemctl", "list-units", "--state=active", "--plain", "--no-legend", unit).Output()
	return err == nil && strings.HasPrefix(string(out), unit+" ")
}

func (h Host) Systemctl(args ...string) error { return h.run("systemctl", args...) }

func (h Host) RotateJournal() error { return h.run("journalctl", "--rotate") }

// tarArgs never includes --dereference: see dataMembers (D101).
// --hard-dereference stores a second hard link to a file as a file, since
// launch restore places only files and directories.
func tarArgs(a Archive) []string {
	args := []string{"--create", "--file=-", "--directory=" + a.Dir, "--hard-dereference"}
	if a.Gzip {
		args = append(args, "--gzip")
	}
	return append(append(args, "--"), a.Members...)
}

// Archive runs tar | age > Out. tar's exit status 1 means a file changed
// while it was read (the secrets, or a [backup] path no experiment owns):
// reported, but the archive is kept.
func (h Host) Archive(ctx context.Context, a Archive) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	tar := exec.CommandContext(ctx, "tar", tarArgs(a)...)
	tar.Stdout, tar.Stderr = w, h.Out
	age := exec.CommandContext(ctx, "age", "--encrypt", "--recipient", a.Recipient, "--output", a.Out)
	age.Stdin, age.Stderr = r, h.Out
	if err := age.Start(); err != nil {
		r.Close()
		w.Close()
		return fmt.Errorf("age: %w", err)
	}
	r.Close()
	terr := tar.Start()
	w.Close()
	if terr == nil {
		terr = tar.Wait()
	}
	if a.TarDone != nil {
		a.TarDone()
	}
	aerr := age.Wait()
	var exit *exec.ExitError
	if errors.As(terr, &exit) && exit.ExitCode() == 1 {
		fmt.Fprintln(h.Out, "tar: some files changed while being read (exit 1); archive kept")
		terr = nil
	}
	if terr != nil {
		return fmt.Errorf("tar: %w", terr)
	}
	if aerr != nil {
		return fmt.Errorf("age: %w", aerr)
	}
	return nil
}
