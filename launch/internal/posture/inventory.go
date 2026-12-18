package posture

import (
	"debug/buildinfo"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Inventory is the box's software supply chain as it is right now (D85):
// the image's packages and toolchains, what launch itself is built from,
// and each experiment's deployed commit, lockfiles and Go binaries. It is
// worked out from the box each run, never kept, and written to
// StateDir/inventory.json for checks to read (and for `jq`).
type Inventory struct {
	Generated time.Time `json:"generated"`
	Hostname  string    `json:"hostname"`
	// Image is IMAGE_VERSION, Fedora is VERSION_ID, from os-release.
	Image  string `json:"image"`
	Fedora string `json:"fedora"`
	Kernel string `json:"kernel"`
	// Toolchains are the image's (toolchains.txt): go, node.
	Toolchains map[string]string `json:"toolchains"`
	// Packages is every installed RPM.
	Packages []Package `json:"packages"`
	// Binaries are gantry's own Go programs.
	Binaries    []Binary     `json:"binaries"`
	Experiments []Experiment `json:"experiments"`
}

type Package struct {
	Name    string `json:"name"`
	Version string `json:"version"` // version-release
	Arch    string `json:"arch"`
}

// Binary is a Go program and the modules it was built from (what
// `go version -m` prints).
type Binary struct {
	Path    string   `json:"path"`
	Go      string   `json:"go"`
	Main    string   `json:"main,omitempty"`
	Modules []Module `json:"modules,omitempty"`
}

type Module struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

// Experiment is one deployed experiment's part of the supply chain.
type Experiment struct {
	Name    string `json:"name"`
	Source  string `json:"source"`
	Commit  string `json:"commit,omitempty"`
	Release string `json:"release,omitempty"`
	// Dir is the deployed release directory; Lockfiles are paths under
	// it (go.sum, package-lock.json, ...), Binaries its Go programs.
	Dir       string   `json:"dir,omitempty"`
	Lockfiles []string `json:"lockfiles,omitempty"`
	Binaries  []Binary `json:"binaries,omitempty"`
}

// ExpRef is what the caller knows about an experiment (from the status
// file).
type ExpRef struct {
	Name, Source, Commit, Release, Dir string
}

// Sources are the host facts the inventory reads beyond files under Root.
type Sources struct {
	Root     string
	Hostname string
	// RPM returns `rpm -qa` as NAME\tVERSION-RELEASE\tARCH lines.
	RPM func() ([]byte, error)
	// Toolchains is toolchains.txt's content.
	Toolchains  []byte
	Binaries    []string // gantry's own Go programs
	Experiments []ExpRef
}

// RPMQuery is the rpm query Sources.RPM runs on the box.
var RPMQuery = []string{"rpm", "-qa", "--qf", `%{NAME}\t%{VERSION}-%{RELEASE}\t%{ARCH}\n`}

// lockfiles are the files that pin an experiment's dependencies.
var lockfiles = map[string]bool{
	"go.mod": true, "go.sum": true,
	"package-lock.json": true, "npm-shrinkwrap.json": true,
	"yarn.lock": true, "pnpm-lock.yaml": true,
}

// Collect builds the inventory. A source that can't be read leaves its
// part empty rather than failing the run: the checks say what's missing.
func Collect(s Sources, now time.Time) Inventory {
	inv := Inventory{Generated: now.UTC().Truncate(time.Second), Hostname: s.Hostname,
		Toolchains: map[string]string{}, Packages: []Package{}, Binaries: []Binary{}, Experiments: []Experiment{}}
	osr := readKV(filepath.Join(s.Root, "usr/lib/os-release"))
	inv.Image, inv.Fedora = osr["IMAGE_VERSION"], osr["VERSION_ID"]
	if b, err := os.ReadFile(filepath.Join(s.Root, "proc/sys/kernel/osrelease")); err == nil {
		inv.Kernel = strings.TrimSpace(string(b))
	}
	for _, l := range strings.Split(string(s.Toolchains), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			inv.Toolchains[k] = strings.TrimSpace(v)
		}
	}
	if s.RPM != nil {
		if out, err := s.RPM(); err == nil {
			inv.Packages = parseRPM(out)
		}
	}
	for _, p := range s.Binaries {
		if b, ok := goBinary(filepath.Join(s.Root, p), p); ok {
			inv.Binaries = append(inv.Binaries, b)
		}
	}
	for _, e := range s.Experiments {
		x := Experiment{Name: e.Name, Source: e.Source, Commit: e.Commit, Release: e.Release, Dir: e.Dir}
		if e.Dir != "" {
			x.Lockfiles, x.Binaries = scanRelease(filepath.Join(s.Root, e.Dir), e.Dir)
		}
		inv.Experiments = append(inv.Experiments, x)
	}
	return inv
}

func parseRPM(out []byte) []Package {
	ps := []Package{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 3 || f[0] == "gpg-pubkey" {
			continue
		}
		ps = append(ps, Package{Name: f[0], Version: f[1], Arch: f[2]})
	}
	sort.Slice(ps, func(i, j int) bool {
		if ps[i].Name != ps[j].Name {
			return ps[i].Name < ps[j].Name
		}
		return ps[i].Arch < ps[j].Arch
	})
	return ps
}

// goBinary reads a Go program's build info; ok is false for anything
// that isn't one.
func goBinary(path, shown string) (Binary, bool) {
	bi, err := buildinfo.ReadFile(path)
	if err != nil {
		return Binary{}, false
	}
	b := Binary{Path: shown, Go: bi.GoVersion, Main: bi.Main.Path}
	for _, d := range bi.Deps {
		m := d
		if d.Replace != nil {
			m = d.Replace
		}
		b.Modules = append(b.Modules, Module{Path: m.Path, Version: m.Version})
	}
	return b, true
}

// maxBinary skips files too large to be worth opening as programs.
const maxBinary = 512 << 20

// scanRelease finds the lockfiles and Go programs in a release, skipping
// node_modules (its packages are what package-lock.json already lists)
// and .git. Paths are reported as on the box.
func scanRelease(dir, shown string) (locks []string, bins []Binary) {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || n == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		on := filepath.Join(shown, rel)
		if lockfiles[d.Name()] {
			locks = append(locks, on)
			return nil
		}
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 || fi.Size() > maxBinary {
			return nil
		}
		if b, ok := goBinary(p, on); ok {
			bins = append(bins, b)
		}
		return nil
	})
	return locks, bins
}

func readKV(path string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			out[k] = strings.Trim(v, `"'`)
		}
	}
	return out
}
