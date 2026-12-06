// Command launch is gantry's thin layer over git and systemd: it validates
// host.toml, renders native config from it, and (in later milestones) syncs
// experiments onto the box. Everything it produces is inspectable with
// standard tools; it never holds state that isn't in git.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/manifest"
	"github.com/jasonrdsouza/gantry/launch/internal/render"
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
		fmt.Printf("%s: ok (%s; %s)\n", file, m.Name, kind)
	case "version":
		fmt.Println(version)
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "launch: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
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
