package syncer

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Git keeps one partial clone per source repo under Dir, shared by every
// experiment from that repo. Clones are partial (--filter=blob:none): a
// fetch moves commits and trees, and file contents arrive only for the
// paths that are checked out (sparse) or read.
type Git struct {
	Dir string
	// TokenFile is read by git's credential helper only when github.com
	// asks for credentials (a private repo). The token never appears in
	// argv, the environment or a config file, or goes to another host.
	TokenFile string
	// URL maps a repo (github.com/owner/name) to a clone URL; tests point
	// it at local repos.
	URL func(repo string) string
}

func (g *Git) dir(repo string) string { return filepath.Join(g.Dir, filepath.FromSlash(repo)) }

func (g *Git) url(repo string) string {
	if g.URL != nil {
		return g.URL(repo)
	}
	return "https://" + repo + ".git"
}

func (g *Git) cmd(dir string, args ...string) *exec.Cmd {
	base := []string{"-c", "credential.helper="}
	if g.TokenFile != "" {
		// A shell function as the helper: git runs it only on a 401, as
		// root, and it prints the token from the file. Single quotes are
		// safe: hostcfg only allows clean paths under /etc/gantry/secrets.
		helper := fmt.Sprintf(`!f() { test "$1" = get || exit 0; echo username=x-access-token; printf 'password='; cat '%s'; }; f`, g.TokenFile)
		base = append(base, "-c", "credential.https://github.com.helper="+helper)
	}
	if dir != "" {
		base = append(base, "-C", dir)
	}
	c := exec.Command("git", append(base, args...)...)
	// No user or system git config, and never prompt. A transfer slower
	// than 1 KB/s for a minute is given up, so a stalled server can't hold
	// launch's lock, which the backup waits for (D102).
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_HTTP_LOW_SPEED_LIMIT=1000", "GIT_HTTP_LOW_SPEED_TIME=60")
	return c
}

func (g *Git) run(dir string, args ...string) (string, error) {
	var out, errb bytes.Buffer
	c := g.cmd(dir, args...)
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// Has reports whether a clone of repo exists, usable even if a fetch fails.
func (g *Git) Has(repo string) bool {
	_, err := os.Stat(filepath.Join(g.dir(repo), ".git"))
	return err == nil
}

// Fetch clones repo if needed, then fetches every branch.
func (g *Git) Fetch(repo string) error {
	d := g.dir(repo)
	if !g.Has(repo) {
		if err := os.MkdirAll(filepath.Dir(d), 0o700); err != nil {
			return err
		}
		os.RemoveAll(d) // a half-finished earlier clone
		if _, err := g.run("", "clone", "--quiet", "--filter=blob:none", "--no-checkout", g.url(repo), d); err != nil {
			return err
		}
		return nil
	}
	_, err := g.run(d, "fetch", "--quiet", "--prune", "origin")
	return err
}

// RevParse resolves a revision (e.g. origin/main:hello) to an object id.
func (g *Git) RevParse(repo, rev string) (string, error) {
	return g.run(g.dir(repo), "rev-parse", "--verify", "--quiet", rev)
}

// Show returns a file's contents at a revision (fetching that blob only).
func (g *Git) Show(repo, rev string) ([]byte, error) {
	out, err := g.run(g.dir(repo), "cat-file", "blob", rev)
	return []byte(out + "\n"), err
}

// Export writes the tree of path at commit into dst. The sparse checkout
// fetches that folder's files in one batch; git archive then copies the
// tree, so dst holds just the experiment's folder, without .git.
func (g *Git) Export(repo, commit, path, dst string) error {
	d := g.dir(repo)
	if path == "" {
		if _, err := g.run(d, "sparse-checkout", "disable"); err != nil {
			return err
		}
	} else if _, err := g.run(d, "sparse-checkout", "set", "--cone", path); err != nil {
		return err
	}
	if _, err := g.run(d, "checkout", "--quiet", "--detach", "--force", commit); err != nil {
		return err
	}
	treeish := commit + ":" + path
	archive := g.cmd(d, "archive", "--format=tar", treeish)
	untar := exec.Command("tar", "-x", "-C", dst)
	pipe, err := archive.StdoutPipe()
	if err != nil {
		return err
	}
	var aerr, terr bytes.Buffer
	archive.Stderr, untar.Stderr, untar.Stdin = &aerr, &terr, pipe
	if err := untar.Start(); err != nil {
		return err
	}
	if err := archive.Run(); err != nil {
		untar.Wait()
		return fmt.Errorf("git archive %s: %v: %s", treeish, err, strings.TrimSpace(aerr.String()))
	}
	if err := untar.Wait(); err != nil {
		return fmt.Errorf("tar: %v: %s", err, strings.TrimSpace(terr.String()))
	}
	return nil
}
