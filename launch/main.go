// Command launch is gantry's thin layer over git and systemd: it validates
// host.toml, renders native config from it, and (in later milestones) syncs
// experiments onto the box. Everything it produces is inspectable with
// standard tools; it never holds state that isn't in git.
package main

import (
	"context"
	"fmt"
	"github.com/jasonrdsouza/gantry/launch/internal/history"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/backup"
	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/manifest"
	"github.com/jasonrdsouza/gantry/launch/internal/render"
	"github.com/jasonrdsouza/gantry/launch/internal/syncer"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage: launch <command> [args]

commands:
  validate <host.toml>     check host.toml; prints every problem, exits non-zero if any
  host-config <host.toml>  print host.toml without [[experiment]] entries (what the image ships)
  render-image <host.toml> <root>
                           write the build-time config files (users, sshd, ...) under <root>
  validate-manifest <dir|launch.toml>
                           check an experiment's launch.toml
  version                  print the launch version

on the laptop, in the OS repo checkout (opens an auto-merging PR):
  add <repo> [--path DIR] [--branch BRANCH] [--name NAME] [--public]
                           add an [[experiment]] entry to host.toml, named
                           after its folder unless --name says otherwise
  rm <name>                remove an experiment's entry (its data stays on the box)

on the laptop, in the OS repo checkout (gcloud signed in, age, ssh):
  restore <ssh destination> [--archive NAME] [--identity FILE] [--force] [--yes]
                           put a backup's secrets and experiment data back on a
                           box: the newest archive unless --archive names one,
                           decrypted with --identity (default ~/.ssh/id_age).
                           Only to a host already in known_hosts whose hostname
                           is host.toml's, after a confirmation (--yes skips it).
                           Data on the box is moved aside, never deleted;
                           --force replaces secrets that differ from the archive's

on the box:
  ls [--json]              what runs, its state and health (reads /run/gantry/status.json)
  logs [-f] [--build] <name> [journalctl options]
                           an experiment's logs, or its builds' with --build

on the box (sudo):
  shell <name>             a shell inside the experiment's own sandbox (commands from stdin if piped)
  sync                     run launch-sync now and show its log
  rebuild <name>           rebuild an experiment at the next sync, even if unchanged; sync
  rollback <name>          pin an experiment to its previous release until its folder changes; sync
  rollback --clear <name>  remove the pin; sync
  backup                   run tonight's backup now and show its log
  posture                  run the security posture checks now and show what they found

internal:
  sync --run [--ref BRANCH]
                           one sync, as launch-sync.service runs it (--ref: read host.toml
                           from another branch, for testing)
  status-refresh           update the status file's live fields (launch-status.timer)
  backup --run             one backup, as gantry-backup.service runs it
  posture --run [--checks DIR] [--state DIR]
                           one posture run, as gantry-posture.service runs it
  restore --check          what restore would touch here: hostname, image, secrets, data (sudo)
  restore --receive [--force]
                           the box's half of restore: a decrypted archive on stdin (sudo)
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "validate":
		h := mustLoad(args)
		fmt.Printf("%s: ok (%d experiments)\n", args[0], len(h.Experiments))
	case "host-config":
		out, err := mustLoad(args).HostConfig()
		if err != nil {
			fatal("host-config: %v", err)
		}
		os.Stdout.Write(out)
	case "render-image":
		if len(args) != 2 {
			fatal("usage: launch render-image <host.toml> <output-root>")
		}
		h := mustLoad(args[:1])
		if err := render.Write(args[1], render.Image(h)); err != nil {
			fatal("render-image: %v", err)
		}
	case "validate-manifest":
		if len(args) != 1 {
			fatal("usage: launch validate-manifest <dir|launch.toml>")
		}
		file := args[0]
		if st, err := os.Stat(file); err == nil && st.IsDir() {
			file = filepath.Join(file, manifest.File)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			fatal("%v", err)
		}
		m, err := manifest.Parse(data)
		if err != nil {
			fatal("%s is invalid:\n%v", file, err)
		}
		kind := "run: " + m.Run
		if m.Static != "" {
			kind = "static: " + m.Static
		}
		fmt.Printf("%s: ok (%s)\n", file, kind)
	case "sync":
		if len(args) > 0 && args[0] == "--run" {
			ref := "main"
			if len(args) == 3 && args[1] == "--ref" {
				ref = args[2]
			} else if len(args) != 1 {
				fatal("usage: launch sync --run [--ref BRANCH]")
			}
			if err := newSyncer(ref).Run(); err != nil {
				fatal("sync failed:\n%v", err)
			}
			return
		}
		runSync()
	case "rebuild":
		if len(args) != 1 {
			fatal("usage: launch rebuild <name>")
		}
		needRoot("rebuild")
		if err := newSyncer("main").Rebuild(args[0]); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("%s: marked for rebuild\n", args[0])
		runSync()
	case "rollback":
		clear := len(args) == 2 && args[0] == "--clear"
		if len(args) != 1 && !clear {
			fatal("usage: launch rollback [--clear] <name>")
		}
		needRoot("rollback")
		msg, err := newSyncer("main").Rollback(args[len(args)-1], clear)
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("%s: %s\n", args[len(args)-1], msg)
		runSync()
	case "backup":
		if len(args) == 1 && args[0] == "--run" {
			needRoot("backup")
			if err := runBackup(); err != nil {
				fatal("backup failed:\n%v", err)
			}
			return
		}
		if len(args) != 0 {
			fatal("usage: sudo launch backup")
		}
		runUnit("gantry-backup.service", "backup")
	case "add":
		cmdAdd(args)
	case "rm":
		cmdRm(args)
	case "restore":
		cmdRestore(args)
	case "posture":
		cmdPosture(args)
	case "ls":
		cmdLs(args)
	case "logs":
		cmdLogs(args)
	case "shell":
		cmdShell(args)
	case "status-refresh":
		needRoot("status-refresh")
		if err := newSyncer("main").RefreshStatus(); err != nil {
			fatal("%v", err)
		}
	case "version":
		fmt.Println(version)
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "launch: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
}

const (
	imageHostConfig = "/usr/share/gantry/host.toml"
	toolchainsFile  = "/usr/share/gantry/toolchains.txt"
	alertBin        = "/usr/libexec/gantry/alert"
)

func newSyncer(ref string) *syncer.Syncer {
	h := mustLoad([]string{imageHostConfig})
	tc, err := os.ReadFile(toolchainsFile)
	if err != nil {
		fatal("%v", err)
	}
	return &syncer.Syncer{
		Root: "/", Host: h, Toolchains: tc, Ref: ref,
		Git:     &syncer.Git{Dir: render.CacheDir + "/src", TokenFile: h.Launch.RepoTokenFile},
		Sys:     syncer.Host{AlertBin: alertBin},
		Out:     os.Stdout,
		IPCheck: history.NewIPChecker(),
	}
}

// runSync starts launch-sync.service, which waits for the run to finish
// (it's a oneshot), then shows that run's log. Running through the unit
// keeps manual syncs identical to timer syncs: same sandbox, same alerts.
func runSync() { runUnit("launch-sync.service", "sync") }

// runUnit starts a oneshot unit, waits for it, and shows that run's log.
func runUnit(unit, cmd string) {
	needRoot(cmd)
	err := exec.Command("systemctl", "start", unit).Run()
	id, _ := exec.Command("systemctl", "show", "-p", "InvocationID", "--value", unit).Output()
	if inv := strings.TrimSpace(string(id)); inv != "" {
		j := exec.Command("journalctl", "--no-pager", "-o", "cat", "_SYSTEMD_INVOCATION_ID="+inv)
		j.Stdout, j.Stderr = os.Stdout, os.Stderr
		j.Run()
	}
	if err != nil {
		fatal("%s failed (an alert issue opens for it): %v", unit, err)
	}
}

// runBackup is one backup, as gantry-backup.service runs it. SIGTERM (the unit
// being stopped) cancels it, and any experiment it stopped starts again.
func runBackup() error {
	h := mustLoad([]string{imageHostConfig})
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	store := backup.NewGCS(h.Backup.Bucket, h.Backup.CredentialsFile)
	store.Out = os.Stdout
	if err := store.RecordKeyType(backup.UploadKeyTypeFile); err != nil {
		fmt.Printf("couldn't record the upload key's type: %v\n", err) // the upload itself will say more
	}
	b := &backup.Backup{
		Root: "/", Host: h,
		Sys:   backup.Host{Out: os.Stdout},
		Store: store,
		Lock:  func() (func(), error) { return syncer.Lock(render.CacheDir + "/state") },
		Now:   time.Now,
		Out:   os.Stdout,
	}
	return b.Run(ctx)
}

func needRoot(cmd string) {
	if os.Geteuid() != 0 {
		fatal("%s changes the box's state: run it with sudo (sudo launch %s ...)", cmd, cmd)
	}
}

func mustLoad(args []string) *hostcfg.Host {
	if len(args) != 1 {
		fatal("expected exactly one host.toml path")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		fatal("%v", err)
	}
	h, err := hostcfg.Parse(data)
	if err != nil {
		fatal("%s is invalid:\n%v", args[0], err)
	}
	return h
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "launch: "+format+"\n", a...)
	os.Exit(1)
}
