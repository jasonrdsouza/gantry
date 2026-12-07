package main

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/hostedit"
)

// cmdAdd and cmdRm change desired state, so they run on the laptop, in the
// OS repo checkout, and open a PR (D49): main requires one. They edit
// host.toml as it is on origin/main, in a temporary worktree, so the
// checkout they run in is never touched. With auto-merge on, the PR merges
// itself once CI validates host.toml, and the box picks it up within one
// sync.
func cmdAdd(args []string) {
	var e hostcfg.Experiment
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--public":
			e.Public = true
		case (a == "--path" || a == "--branch") && i+1 < len(args):
			if a == "--path" {
				e.Path = strings.Trim(args[i+1], "/")
			} else {
				e.Branch = args[i+1]
			}
			i++
		case e.Repo == "" && !strings.HasPrefix(a, "-"):
			e.Repo = strings.TrimSuffix(strings.TrimPrefix(a, "https://"), ".git")
		default:
			fatal("usage: launch add <repo> [--path DIR] [--branch BRANCH] [--public]")
		}
	}
	if e.Repo == "" {
		fatal("usage: launch add <repo> [--path DIR] [--branch BRANCH] [--public]")
	}
	label := path.Base(e.Repo)
	if e.Path != "" {
		label = path.Base(e.Path)
	}
	editHost("add-"+label, func(src []byte) ([]byte, string, error) {
		out, err := hostedit.Add(src, e)
		if e.Branch == "" {
			e.Branch = "main"
		}
		access := "private"
		if e.Public {
			access = "public"
		}
		return out, fmt.Sprintf("launch add %s (%s)", hostedit.Source(e), access), err
	})
}

func cmdRm(args []string) {
	if len(args) != 1 {
		fatal("usage: launch rm <name>")
	}
	editHost("rm-"+path.Base(args[0]), func(src []byte) ([]byte, string, error) {
		out, x, err := hostedit.Remove(src, args[0])
		return out, "launch rm " + hostedit.Source(x), err
	})
}

func editHost(branchSuffix string, edit func([]byte) ([]byte, string, error)) {
	top := strings.TrimSpace(output("git", "rev-parse", "--show-toplevel"))
	if _, err := os.Stat(filepath.Join(top, "host.toml")); err != nil {
		fatal("run this in the OS repo checkout (no host.toml in %s)", top)
	}
	branch := "launch/" + branchSuffix
	run(top, "git", "fetch", "--quiet", "origin", "main")
	src := []byte(output("git", "-C", top, "show", "origin/main:host.toml"))
	out, msg, err := edit(src)
	if err != nil {
		fatal("%v", err)
	}
	tmp, err := os.MkdirTemp("", "launch-edit-")
	if err != nil {
		fatal("%v", err)
	}
	wt := filepath.Join(tmp, "repo")
	defer func() {
		exec.Command("git", "-C", top, "worktree", "remove", "--force", wt).Run()
		exec.Command("git", "-C", top, "branch", "-D", branch).Run()
		os.RemoveAll(tmp)
	}()
	run(top, "git", "worktree", "add", "--quiet", "-b", branch, wt, "origin/main")
	if err := os.WriteFile(filepath.Join(wt, "host.toml"), out, 0o644); err != nil {
		fatal("%v", err)
	}
	run(wt, "git", "commit", "--quiet", "-m", msg, "--", "host.toml")
	run(wt, "git", "push", "--quiet", "-u", "origin", branch)
	url := strings.TrimSpace(outputIn(wt, "gh", "pr", "create", "--fill", "--head", branch, "--base", "main"))
	if err := exec.Command("gh", "pr", "merge", "--auto", "--merge", url).Run(); err != nil {
		fmt.Printf("%s\n%s (auto-merge couldn't be turned on: merge it yourself)\n", msg, url)
		return
	}
	fmt.Printf("%s\n%s\nIt merges itself once CI passes; the box applies it within one sync (or run `sudo launch sync` there).\n", msg, url)
}

func run(dir string, name string, args ...string) {
	c := exec.Command(name, args...)
	c.Dir, c.Stdout, c.Stderr = dir, os.Stderr, os.Stderr
	if err := c.Run(); err != nil {
		fatal("%s %s: %v", name, strings.Join(args, " "), err)
	}
}

func output(name string, args ...string) string { return outputIn("", name, args...) }

func outputIn(dir, name string, args ...string) string {
	c := exec.Command(name, args...)
	c.Dir, c.Stderr = dir, os.Stderr
	out, err := c.Output()
	if err != nil {
		fatal("%s %s: %v", name, strings.Join(args, " "), err)
	}
	return string(out)
}
