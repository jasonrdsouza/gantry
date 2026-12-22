package syncer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCheckRelease(t *testing.T) {
	link := func(target, name string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, dir string)
		ok    bool
	}{
		{"plain tree", func(*testing.T, string) {}, true},
		{"link to a file inside", link("a/b/file", "l"), true},
		{"link up and back down, still inside", link("../../a/b/file", "a/b/l"), true},
		{"dangling link inside", link("missing", "l"), true},
		{"absolute link", link("/etc/passwd", "l"), false},
		{"link to a file outside", link("../outside", "l"), false},
		{"link to a file outside that doesn't exist", link("../missing", "l"), false},
		// Reads as a/outside, but a/b/up is the root, so it lands outside.
		{"link that leaves through another link", func(t *testing.T, dir string) {
			link("../..", "a/b/up")(t, dir)
			link("up/../outside", "a/b/l")(t, dir)
		}, false},
		{"pipe", func(t *testing.T, dir string) {
			if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"the directory itself is a link", func(t *testing.T, dir string) {
			if err := os.Rename(dir, dir+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dir+".real", dir); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tmp := t.TempDir()
			dir := filepath.Join(tmp, "src")
			if err := os.MkdirAll(filepath.Join(dir, "a/b"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{filepath.Join(dir, "a/b/file"), filepath.Join(tmp, "outside")} {
				if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			c.setup(t, dir)
			err := checkRelease(dir)
			var ref *refusedError
			if c.ok && err != nil {
				t.Errorf("refused: %v", err)
			}
			if !c.ok && !errors.As(err, &ref) {
				t.Errorf("not refused: %v", err)
			}
		})
	}
}

// A build that succeeds but leaves an unsafe release is never deployed,
// and gets an issue that stays open until the folder is fixed.
func TestUnsafeReleaseRefused(t *testing.T) {
	const site = "build = \"mkdir -p dist && echo %s > dist/index.html%s\"\nstatic = \"dist\"\n"
	toml := func(v, extra string) string {
		return strings.Replace(strings.Replace(site, "%s", v, 1), "%s", extra, 1)
	}
	for name, extra := range map[string]string{
		"link in the output":      " && ln -s /etc/passwd dist/keys",
		"source directory linked": " && cd .. && mv src real && ln -s real src",
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.moon.write(map[string]string{"hello/launch.toml": toml("v1", "")})
			if err := e.sync(); err != nil {
				t.Fatal(err)
			}
			good := e.current("hello")

			e.moon.write(map[string]string{"hello/launch.toml": toml("v2", extra)})
			if err := e.sync(); err != nil {
				t.Fatalf("a refused release must not fail the sync: %v", err)
			}
			if e.current("hello") != good || !strings.Contains(e.file("var/cache/launch/releases/hello/current/dist/index.html"), "v1") {
				t.Error("the refused release replaced the running one")
			}
			if ents, _ := os.ReadDir(e.s.releases("hello")); len(ents) != 2 { // good + current
				t.Errorf("the refused release was kept: %v", ents)
			}
			if !e.sys.did("alert open launch-hello") || e.sys.did("alert resolve launch-hello") {
				t.Errorf("no issue, or closed at once: %v", e.sys.calls)
			}

			// Next sync: not rebuilt, issue neither repeated nor closed.
			builds := e.sys.builds
			e.sync()
			if e.sys.builds != builds || e.sys.did("alert open") || e.sys.did("alert resolve launch-hello") {
				t.Errorf("second sync: %d builds, calls %v", e.sys.builds-builds, e.sys.calls)
			}

			e.moon.write(map[string]string{"hello/launch.toml": toml("v3", "")})
			e.sync()
			if e.current("hello") == good || e.state("hello").Refused != "" || !e.sys.did("alert resolve launch-hello") {
				t.Errorf("fix not deployed: state=%+v calls=%v", e.state("hello"), e.sys.calls)
			}
		})
	}
}

// A link committed to the repo is refused before anything builds.
func TestCommittedUnsafeLinkRefused(t *testing.T) {
	e := setup(t)
	if err := os.Symlink("/etc/passwd", filepath.Join(e.moon.dir, "hello/keys")); err != nil {
		t.Fatal(err)
	}
	e.moon.write(nil)
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	if e.sys.builds != 0 || e.current("hello") != "" || !e.sys.did("alert open launch-hello") {
		t.Errorf("builds=%d current=%q calls=%v", e.sys.builds, e.current("hello"), e.sys.calls)
	}
}
