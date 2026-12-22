package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/posture"
	"github.com/jasonrdsouza/gantry/launch/internal/render"
	"github.com/jasonrdsouza/gantry/launch/internal/status"
)

// launch posture (D85): `sudo launch posture` runs gantry-posture.service
// now and shows its log; `--run` is the run itself, as the unit does it.
// --checks and --state point at another folder of checks and another
// place for the results, for trying checks out without touching the
// box's own.
func cmdPosture(args []string) {
	if len(args) == 0 {
		runUnit("gantry-posture.service", "posture")
		return
	}
	checks, state := posture.Dir, posture.StateDir
	if args[0] != "--run" {
		fatal("usage: sudo launch posture")
	}
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--checks" && i+1 < len(args):
			checks = args[i+1]
			i++
		case args[i] == "--state" && i+1 < len(args):
			state = args[i+1]
			i++
		default:
			fatal("usage: launch posture --run [--checks DIR] [--state DIR]")
		}
	}
	needRoot("posture")
	if err := os.MkdirAll(state, 0o755); err != nil {
		fatal("%v", err)
	}

	// The inventory first: the checks read it.
	host, _ := os.Hostname()
	tc, _ := os.ReadFile(toolchainsFile)
	var exps []posture.ExpRef
	if st, err := status.Read(status.Path); err == nil {
		for _, e := range st.Experiments {
			r := posture.ExpRef{Name: e.Name, Source: e.Source, Commit: e.Commit, Release: e.Release}
			if e.Release != "" {
				r.Dir = render.ReleasesDir + "/" + e.Name + "/" + e.Release
			}
			exps = append(exps, r)
		}
	}
	inv := posture.Collect(posture.Sources{
		Root: "/", Hostname: host, Toolchains: tc,
		RPM:         func() ([]byte, error) { return exec.Command(posture.RPMQuery[0], posture.RPMQuery[1:]...).Output() },
		Binaries:    []string{"/usr/bin/launch", "/usr/libexec/gantry/alert", "/usr/libexec/gantry/govulncheck", "/usr/local/bin/esbuild"},
		Experiments: exps,
	}, time.Now())
	invPath := filepath.Join(state, posture.InventoryFile)
	if err := posture.WriteJSON(invPath, inv); err != nil {
		fatal("%v", err)
	}

	cs, err := posture.Run(context.Background(), checks, []string{
		"GANTRY_INVENTORY=" + invPath,
		"GANTRY_HOST_CONFIG=" + imageHostConfig,
	})
	if err != nil {
		fatal("%v", err)
	}
	seenPath := filepath.Join(state, posture.SeenFile)
	r, seen := posture.Judge(cs, posture.ReadSeen(seenPath), time.Now())
	if err := posture.WriteJSON(filepath.Join(state, posture.ReportFile), r); err != nil {
		fatal("%v", err)
	}
	if err := posture.WriteJSON(seenPath, seen); err != nil {
		fatal("%v", err)
	}
	os.Stdout.WriteString(r.Lines())
	if r.Fail > 0 {
		os.Exit(1)
	}
}
