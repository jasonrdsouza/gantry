package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// Host is the real System: the standard commands, output to Out (the
// journal, under backup.service).
type Host struct {
	Out io.Writer
	// Props returns the systemd-run properties of an experiment's sandbox
	// (its unit file plus rendered drop-in, as `launch shell` uses).
	Props func(name string) ([]string, error)
}

func (h Host) run(name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Stdout, c.Stderr = h.Out, h.Out
	return c.Run()
}

func (h Host) Active(unit string) bool {
	return exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil
}

func (h Host) Systemctl(args ...string) error { return h.run("systemctl", args...) }

func (h Host) RotateJournal() error { return h.run("journalctl", "--rotate") }

// SandboxTimeout bounds an experiment's backup command.
const SandboxTimeout = "15min"

func (h Host) InSandbox(ctx context.Context, name, cmd string) error {
	props, err := h.Props(name)
	if err != nil {
		return err
	}
	argv := []string{"--pipe", "--wait", "--collect", "--quiet",
		"--unit=launch-backup-" + name, "--description=launch backup command for " + name}
	for _, p := range props {
		argv = append(argv, "--property="+p)
	}
	argv = append(argv, "--property=RuntimeMaxSec="+SandboxTimeout, "/usr/bin/sh", "-c", cmd)
	c := exec.CommandContext(ctx, "systemd-run", argv...)
	c.Stdout, c.Stderr = h.Out, h.Out
	return c.Run()
}

// Archive runs tar | age > Out. tar's exit status 1 means a file changed
// while it was read: expected for an experiment that kept running because
// it wrote its own snapshot, so it's reported but not a failure.
func (h Host) Archive(ctx context.Context, a Archive) error {
	targs := []string{"--create", "--file=-", "--directory=" + a.Dir}
	if a.Gzip {
		targs = append(targs, "--gzip")
	}
	if a.Dereference {
		targs = append(targs, "--dereference")
	}
	if len(a.Exclude) > 0 {
		targs = append(targs, "--anchored", "--no-wildcards")
		for _, e := range a.Exclude {
			targs = append(targs, "--exclude="+e)
		}
	}
	targs = append(append(targs, "--"), a.Members...)

	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	tar := exec.CommandContext(ctx, "tar", targs...)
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
