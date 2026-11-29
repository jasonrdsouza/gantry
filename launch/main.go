// Command launch is gantry's thin layer over git and systemd: it validates
// host.toml, renders native config from it, and (in later milestones) syncs
// experiments onto the box. Everything it produces is inspectable with
// standard tools; it never holds state that isn't in git.
package main

import (
	"fmt"
	"os"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage: launch <command> [args]

commands:
  validate <host.toml>     check host.toml; prints every problem, exits non-zero if any
  host-config <host.toml>  print host.toml without [[experiment]] entries (what the image ships)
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
