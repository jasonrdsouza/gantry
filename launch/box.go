package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/render"
	"github.com/jasonrdsouza/gantry/launch/internal/sandbox"
	"github.com/jasonrdsouza/gantry/launch/internal/status"
)

// cmdLs prints the status file (D53). It reads only that file, so it
// needs no privileges and works over plain ssh.
func cmdLs(args []string) {
	if len(args) == 1 && args[0] == "--json" {
		b, err := os.ReadFile(status.Path)
		if err != nil {
			fatal("%v (has launch-sync run since boot?)", err)
		}
		os.Stdout.Write(b)
		return
	}
	if len(args) != 0 {
		fatal("usage: launch ls [--json]")
	}
	st, err := status.Read(status.Path)
	if err != nil {
		fatal("%v (has launch-sync run since boot?)", err)
	}
	now := time.Now()
	sync := "ok"
	if !st.Sync.OK {
		sync = "FAILED"
	}
	fmt.Printf("%s  image %s  up %s  last sync %s ago: %s  (as of %s ago)\n",
		st.Hostname, st.Image, ago(now, st.Booted), ago(now, st.Sync.Finished), sync, ago(now, st.Refreshed))
	if st.Sync.Error != "" {
		fmt.Printf("  ! %s\n", strings.ReplaceAll(st.Sync.Error, "\n", "\n    "))
	}
	if len(st.Experiments) == 0 {
		fmt.Println("\nno experiments in host.toml")
		return
	}
	fmt.Println()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATE\tHEALTH\tACCESS\tRELEASE\tURL")
	for _, e := range st.Experiments {
		health := "ok"
		if !e.Healthy {
			health = "DOWN"
		}
		access := "private"
		if e.Public {
			access = "public"
		}
		rel := e.Release
		if len(rel) > 12 {
			rel = rel[:12]
		}
		if e.Pinned {
			rel += " (pinned)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", e.Name, e.State, health, access, orDash(rel), orDash(e.URL))
	}
	w.Flush()
	for _, e := range st.Experiments {
		if e.Problem != "" {
			fmt.Printf("\n%s: %s", e.Name, e.Problem)
		}
	}
	fmt.Println()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ago formats the time since t roughly: 45s, 12m, 5h3m, 2d4h.
func ago(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
}

// cmdLogs wraps journalctl for an experiment's unit or its builds. Extra
// arguments go to journalctl. Not limited to this boot: logs from before
// an update reboot stay readable (persistent journal).
func cmdLogs(args []string) {
	unit, follow, build := "", false, false
	var extra []string
	for _, a := range args {
		switch {
		case a == "-f" || a == "--follow":
			follow = true
		case a == "--build":
			build = true
		case unit == "" && !strings.HasPrefix(a, "-"):
			unit = a
		default:
			extra = append(extra, a)
		}
	}
	if unit == "" {
		fatal("usage: launch logs [-f] [--build] <name> [journalctl options]")
	}
	name := unit
	unit = "launch@" + name + ".service"
	if build {
		unit = "launch-build-" + name + ".service"
	}
	argv := []string{"journalctl", "--unit=" + unit}
	if follow {
		argv = append(argv, "--follow", "--lines=50")
	} else {
		argv = append(argv, "--lines=200", "--no-pager")
	}
	argv = append(argv, extra...)
	execv(argv)
}

// cmdShell opens a shell inside an experiment's own sandbox (D33): a
// transient unit with every [Service] setting of launch@<name>, so it
// runs as the experiment's user, sees what the experiment sees, and can
// write only where it can.
func cmdShell(args []string) {
	if len(args) != 1 {
		fatal("usage: sudo launch shell <name>")
	}
	needRoot("shell")
	name := args[0]
	props, err := sandboxProps(name)
	if err != nil {
		fatal("%v", err)
	}
	// With a terminal, an interactive shell; otherwise (a script piped
	// in) a shell reading commands from stdin.
	tty := false
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		tty = true
	}
	mode, shell := "--pipe", []string{"/bin/bash", "--norc", "-s"}
	if tty {
		mode, shell = "--pty", []string{"/bin/bash", "--norc", "-i"}
	}
	argv := []string{"systemd-run", mode, "--wait", "--collect", "--quiet",
		fmt.Sprintf("--unit=launch-shell-%s-%d", name, os.Getpid()),
		"--description=launch shell " + name}
	for _, p := range props {
		argv = append(argv, "--property="+p)
	}
	if t := os.Getenv("TERM"); t != "" {
		argv = append(argv, "--setenv=TERM="+t)
	}
	argv = append(argv, shell...)
	fmt.Fprintf(os.Stderr, "Shell in %s's sandbox, as user launch-%s, in its current release.\n"+
		"Writable: /var/lib/launch/%s only. Exit to leave.\n", name, name, name)
	execv(argv)
}

// sandboxProps is an experiment's sandbox as systemd-run properties: the
// launch@ template plus its rendered drop-in (D33).
func sandboxProps(name string) ([]string, error) {
	dropIn := filepath.Join(render.DropInRoot, "launch@"+name+".service.d", "50-launch.conf")
	tmpl, err := os.ReadFile("/usr/lib/systemd/system/launch@.service")
	if err != nil {
		return nil, err
	}
	di, err := os.ReadFile(dropIn)
	if err != nil {
		return nil, fmt.Errorf("%s isn't deployed (no %s); see launch ls", name, dropIn)
	}
	return sandbox.Properties(name, tmpl, di), nil
}

func execv(argv []string) {
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		fatal("%v", err)
	}
	if err := syscall.Exec(bin, argv, os.Environ()); err != nil {
		fatal("%s: %v", argv[0], err)
	}
}
