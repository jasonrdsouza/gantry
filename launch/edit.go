package main

import (
	"fmt"
	"os"
	"os/exec"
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
const addUsage = "usage: launch add <repo> [--path DIR] [--branch BRANCH] [--name NAME] [--public]"

func cmdAdd(args []string) {
	var e hostcfg.Experiment
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--public":
			e.Public = true
		case (a == "--path" || a == "--branch" || a == "--name") && i+1 < len(args):
			switch a {
			case "--path":
				e.Path = strings.Trim(args[i+1], "/")
			case "--name":
				e.Name = args[i+1]
			default:
				e.Branch = args[i+1]
			}
			i++
		case e.Repo == "" && !strings.HasPrefix(a, "-"):
			e.Repo = strings.TrimSuffix(strings.TrimPrefix(a, "https://"), ".git")
		default:
			fatal(addUsage)
		}
	}
	if e.Repo == "" {
		fatal(addUsage)
	}
	if e.Name == "" {
		e.Name = hostedit.DefaultName(e)
	}
	editHost("add-"+e.Name, func(src []byte) (*hostChange, error) {
		out, err := hostedit.Add(src, e)
		if err != nil {
			if strings.Contains(err.Error(), ".name") {
				err = fmt.Errorf("%v\n(choose another name with --name)", err)
			}
			return nil, err
		}
		if e.Branch == "" {
			e.Branch = "main"
		}
		h, err := hostcfg.Parse(out)
		if err != nil {
			return nil, err
		}
		title, body := addText(h, e)
		return &hostChange{out, title, body}, nil
	})
}

func cmdRm(args []string) {
	if len(args) != 1 {
		fatal("usage: launch rm <name>")
	}
	editHost("rm-"+args[0], func(src []byte) (*hostChange, error) {
		out, x, err := hostedit.Remove(src, args[0])
		if err != nil {
			return nil, err
		}
		h, err := hostcfg.Parse(out)
		if err != nil {
			return nil, err
		}
		title, body := rmText(h, x)
		return &hostChange{out, title, body}, nil
	})
}

// hostChange is an edited host.toml and the PR that proposes it.
type hostChange struct {
	out         []byte
	title, body string
}

// addText and rmText describe a change for the PR, and for its commit
// message: a short title, then what happens and how to undo it.
func addText(h *hostcfg.Host, e hostcfg.Experiment) (title, body string) {
	access, how := "private", "private: behind the basic-auth login"
	if e.Public {
		access, how = "public", "public: open to anyone"
	}
	title = fmt.Sprintf("launch add %s (%s)", e.Name, access)
	body = fmt.Sprintf("Adds **%s** to %s: %s.\n\n", e.Name, h.Hostname, where(e)) +
		fmt.Sprintf("- **URL:** https://%s.%s (%s)\n", e.Name, h.Caddy.Domain, how) +
		fmt.Sprintf("- **When:** once this merges, launch-sync builds and starts it within one sync (every %s).\n", h.Launch.SyncInterval) +
		fmt.Sprintf("- **Undo:** `launch rm %s`\n\n", e.Name) +
		"The new `host.toml` entry:\n\n```toml\n" + hostedit.Entry(e) + "```\n\n" +
		"Opened by `launch add`.\n"
	return title, body
}

func rmText(h *hostcfg.Host, x hostcfg.Experiment) (title, body string) {
	undo := "launch add " + x.Repo
	if x.Path != "" {
		undo += " --path " + x.Path
	}
	if x.Branch != "" && x.Branch != "main" {
		undo += " --branch " + x.Branch
	}
	if x.Name != hostedit.DefaultName(x) {
		undo += " --name " + x.Name
	}
	if x.Public {
		undo += " --public"
	}
	title = "launch rm " + x.Name
	body = fmt.Sprintf("Removes **%s** from %s: %s.\n\n", x.Name, h.Hostname, where(x)) +
		fmt.Sprintf("- **When:** once this merges, launch-sync stops it and removes https://%s.%s within one sync (every %s).\n", x.Name, h.Caddy.Domain, h.Launch.SyncInterval) +
		fmt.Sprintf("- **Data:** `/var/lib/launch/%s` stays on the box; adding it back under the same name picks it up again.\n", x.Name) +
		fmt.Sprintf("- **Undo:** `%s`\n\n", undo) +
		"Opened by `launch rm`.\n"
	return title, body
}

// where says where an experiment comes from, for people:
// "`experiments/status` in jasonrdsouza/gantry, branch `main`".
func where(e hostcfg.Experiment) string {
	repo := strings.TrimPrefix(e.Repo, "github.com/")
	branch := e.Branch
	if branch == "" {
		branch = "main"
	}
	if e.Path == "" {
		return fmt.Sprintf("the root of %s, branch `%s`", repo, branch)
	}
	return fmt.Sprintf("`%s` in %s, branch `%s`", e.Path, repo, branch)
}

func editHost(branchSuffix string, edit func([]byte) (*hostChange, error)) {
	if err := editHostPR(branchSuffix, edit); err != nil {
		fatal("%v", err)
	}
}

// editHostPR does the work; it returns errors rather than exiting so the
// temporary worktree and branch are always cleaned up.
func editHostPR(branchSuffix string, edit func([]byte) (*hostChange, error)) error {
	top, err := outputIn("", "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	top = strings.TrimSpace(top)
	if _, err := os.Stat(filepath.Join(top, "host.toml")); err != nil {
		return fmt.Errorf("run this in the OS repo checkout (no host.toml in %s)", top)
	}
	branch := "launch/" + branchSuffix
	if err := run(top, "git", "fetch", "--quiet", "origin", "main"); err != nil {
		return err
	}
	src, err := outputIn(top, "git", "show", "origin/main:host.toml")
	if err != nil {
		return err
	}
	c, err := edit([]byte(src))
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "launch-edit-")
	if err != nil {
		return err
	}
	wt := filepath.Join(tmp, "repo")
	defer func() {
		exec.Command("git", "-C", top, "worktree", "remove", "--force", wt).Run()
		exec.Command("git", "-C", top, "branch", "-D", branch).Run()
		os.RemoveAll(tmp)
	}()
	if err := run(top, "git", "worktree", "add", "--quiet", "-b", branch, wt, "origin/main"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(wt, "host.toml"), c.out, 0o644); err != nil {
		return err
	}
	if err := run(wt, "git", "commit", "--quiet", "-m", c.title+"\n\n"+c.body, "--", "host.toml"); err != nil {
		return err
	}
	if err := run(wt, "git", "push", "--quiet", "-u", "origin", branch); err != nil {
		return err
	}
	url, err := outputIn(wt, "gh", "pr", "create", "--title", c.title, "--body", c.body, "--head", branch, "--base", "main")
	if err != nil {
		return fmt.Errorf("%v (branch %s is pushed; open the PR yourself)", err, branch)
	}
	url = strings.TrimSpace(url)
	if err := exec.Command("gh", "pr", "merge", "--auto", "--merge", url).Run(); err != nil {
		fmt.Printf("%s\n%s (auto-merge couldn't be turned on: merge it yourself)\n", c.title, url)
		return nil
	}
	fmt.Printf("%s\n%s\nIt merges itself once CI passes; the box applies it within one sync (or run `sudo launch sync` there).\n", c.title, url)
	return nil
}

func run(dir string, name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Dir, c.Stdout, c.Stderr = dir, os.Stderr, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("%s %s: %v", name, strings.Join(args, " "), err)
	}
	return nil
}

func outputIn(dir, name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	c.Dir, c.Stderr = dir, os.Stderr
	out, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %v", name, strings.Join(args, " "), err)
	}
	return string(out), nil
}
