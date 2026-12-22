// Package syncer is launch-sync: it makes the experiments running on the
// box match the [[experiment]] entries in host.toml on main. One run:
//
//  1. Fetch host.toml from main and validate it (an invalid one is
//     rejected; the last good one stays in force).
//  2. Fetch each source repo once, and resolve each experiment's folder to
//     a git tree hash plus its launch.toml.
//  3. Build to the side when the tree (or the toolchains) changed, in a
//     sandboxed transient unit.
//  4. Swap `current` to the new release, render units and Caddy routes,
//     restart what changed, and check health; a failed check swaps back.
//  5. Stop experiments that left host.toml (their data stays), and prune
//     old releases.
//
// Everything it writes is derived and lives under /var/cache/launch or
// /run, so losing it costs a rebuild, never a decision.
package syncer

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jasonrdsouza/gantry/launch/internal/history"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/manifest"
	"github.com/jasonrdsouza/gantry/launch/internal/ports"
	"github.com/jasonrdsouza/gantry/launch/internal/render"
	"github.com/jasonrdsouza/gantry/launch/internal/status"
)

const (
	// DeployTimeout is how long a new release has to answer its health
	// check (D44); steady-state checks are quicker.
	DeployTimeout = 30 * time.Second
	SteadyTimeout = 5 * time.Second
	// StableFor is how long an experiment must have run without a restart
	// before a healthy check counts as recovered from a crash loop. Without
	// it, a sync that restarts a crashed experiment sees it healthy for a
	// few seconds and closes the issue, and the next crash opens another
	// (found on the box, D57).
	StableFor = 10 * time.Minute
	// FetchFailLimit consecutive syncs with a failed fetch fail the sync,
	// which alerts (D49). Fewer are logged and ride on cached clones.
	FetchFailLimit = 3
)

type Syncer struct {
	// Root is "/" on the box; tests use a temp dir. Every path launch
	// writes is under it.
	Root string
	// Host is the image's host.toml (host-level settings, no experiments).
	Host *hostcfg.Host
	// Toolchains is the content of /usr/share/gantry/toolchains.txt.
	Toolchains []byte
	// Ref is the OS repo branch host.toml is read from (main).
	Ref string
	Git *Git
	Sys System
	Out io.Writer
	// IPCheck looks up the box's public IP and the ping name's DNS,
	// hourly, for the status page (D73). Nil skips it (tests).
	IPCheck *history.IPChecker

	// reported holds this run's problem issues (key -> title); any issue
	// from the last run that isn't reported again is resolved, so issues
	// close when the problem goes away for any reason, including the
	// entry leaving host.toml.
	reported map[string]string
	// notes holds this run's one-line problem per experiment, for the
	// status file.
	notes map[string]string
	// events is this run's activity, saved at the end (D61).
	events []status.Event
}

func (s *Syncer) p(abs string) string { return filepath.Join(s.Root, abs) }

func (s *Syncer) StateDir() string         { return s.p(render.CacheDir + "/state") }
func (s *Syncer) releases(n string) string { return s.p(render.ReleasesDir + "/" + n) }
func (s *Syncer) buildDir(n string) string { return s.p("/var/cache/private/launch-build/" + n) }
func (s *Syncer) staging(n string) string  { return s.p(render.CacheDir + "/staging/" + n) }

func (s *Syncer) logf(format string, a ...any) { fmt.Fprintf(s.Out, format+"\n", a...) }

// OSRepo is where host.toml lives: the repo alerts go to, which the spec
// defines as the OS repo (D50).
func (s *Syncer) OSRepo() string { return "github.com/" + s.Host.Alerts.Repo }

// ReleaseName is <tree>-<toolchains>: a toolchain change gives every
// experiment a new release name, so it rebuilds even if its folder didn't
// change (spec: toolchain changes rebuild everything).
func ReleaseName(tree string, toolchains []byte) string {
	sum := sha256.Sum256(toolchains)
	return fmt.Sprintf("%.12s-%x", tree, sum[:4])
}

// exp is one [[experiment]] entry as this sync sees it.
type exp struct {
	entry   hostcfg.Experiment
	source  string
	commit  string
	tree    string
	m       *manifest.Manifest // from the branch; nil if it couldn't be read
	problem string             // why it can't be deployed this sync
}

// label is the experiment's name: host.toml sets it (D60), so it's known
// even when the experiment's repo or launch.toml can't be read.
func (x *exp) label() string { return x.entry.Name }

func (x *exp) problemKey() string { return "launch-" + x.entry.Name }

// running is an experiment that has a release to run this sync.
type running struct {
	name     string
	entry    hostcfg.Experiment
	m        *manifest.Manifest // from the current release
	st       *State
	prev     string // release before this sync's deploy, if it deployed
	deployed bool   // current moved this sync
	commit   string // commit the target release is built from
}

// Run is one sync. It returns an error only for problems with the sync
// itself (invalid host.toml, repeated fetch failures); per-experiment
// problems raise their own alerts and don't fail the sync.
func (s *Syncer) Run() error {
	unlock, err := Lock(s.StateDir())
	if err != nil {
		return err
	}
	defer unlock()
	st := store{s.StateDir()}
	var failures []string
	s.reported = map[string]string{}
	s.notes = map[string]string{}
	s.noteBoot(st, time.Now())
	s.noteRuns(st)

	fetched := map[string]error{}
	fetch := func(repo string) error {
		if err, ok := fetched[repo]; ok {
			return err
		}
		err := s.Git.Fetch(repo)
		if err != nil {
			s.logf("fetch %s: %v", repo, err)
		}
		fetched[repo] = err
		return err
	}

	desired, err := s.desired(st, fetch)
	if err != nil {
		failures = append(failures, err.Error())
	}

	exps := s.resolve(desired, fetch)

	var fetchErrs []string
	for repo, err := range fetched {
		if err != nil {
			fetchErrs = append(fetchErrs, repo)
		}
	}
	if len(fetchErrs) > 0 {
		sort.Strings(fetchErrs)
		n := st.counter("fetch-failures") + 1
		st.setCounter("fetch-failures", n)
		msg := fmt.Sprintf("fetch failed for %s (%d sync(s) in a row); using cached clones", strings.Join(fetchErrs, ", "), n)
		s.logf("%s", msg)
		if n >= FetchFailLimit {
			failures = append(failures, msg)
		}
	} else {
		st.setCounter("fetch-failures", 0)
	}

	run, wanted := s.plan(st, exps)
	alloc := s.apply(st, run, exps)
	s.removeGone(st, wanted)
	s.closeStale(st)

	var err2 error
	if len(failures) > 0 {
		err2 = errors.New(strings.Join(failures, "\n"))
	}
	if err := s.writeStatus(run, exps, alloc, err2); err != nil {
		s.logf("status: %v", err)
	}
	return err2
}

// desired returns host.toml from the OS repo's branch, or the last good
// copy when that can't be read or is invalid.
func (s *Syncer) desired(st store, fetch func(string) error) (*hostcfg.Host, error) {
	lastGood := filepath.Join(st.dir, "host.toml")
	repo := s.OSRepo()
	fetch(repo)
	var problem error
	if s.Git.Has(repo) {
		data, err := s.Git.Show(repo, "origin/"+s.Ref+":host.toml")
		if err == nil {
			h, perr := hostcfg.Parse(data)
			if perr == nil {
				writeAtomic(lastGood, data, 0o600)
				return h, nil
			}
			problem = fmt.Errorf("host.toml on %s@%s is invalid; keeping the last good config:\n%v", repo, s.Ref, perr)
		} else {
			problem = fmt.Errorf("can't read host.toml from %s@%s: %v", repo, s.Ref, err)
		}
	} else {
		problem = fmt.Errorf("no clone of %s yet; keeping the last good config", repo)
	}
	s.logf("%v", problem)
	if data, err := os.ReadFile(lastGood); err == nil {
		if h, err := hostcfg.Parse(data); err == nil {
			return h, problem
		}
	}
	return &hostcfg.Host{}, problem
}

// resolve fetches each source repo once and reads each experiment's tree
// hash and launch.toml from its branch.
func (s *Syncer) resolve(h *hostcfg.Host, fetch func(string) error) []*exp {
	var exps []*exp
	for _, e := range h.Experiments {
		x := &exp{entry: e, source: render.Deployed{Entry: e}.Source()}
		exps = append(exps, x)
		fetch(e.Repo)
		if !s.Git.Has(e.Repo) {
			x.problem = fmt.Sprintf("can't clone %s: %v", e.Repo, fetchErrOr(fetch(e.Repo)))
			continue
		}
		commit, err := s.Git.RevParse(e.Repo, "origin/"+e.Branch+"^{commit}")
		if err != nil {
			x.problem = fmt.Sprintf("branch %s not found in %s", e.Branch, e.Repo)
			continue
		}
		tree, err := s.Git.RevParse(e.Repo, commit+":"+e.Path)
		if err != nil {
			x.problem = fmt.Sprintf("path %q not found on %s", e.Path, e.Branch)
			continue
		}
		x.commit, x.tree = commit, tree
		data, err := s.Git.Show(e.Repo, tree+":"+manifest.File)
		if err != nil {
			x.problem = fmt.Sprintf("no %s in %s", manifest.File, x.source)
			continue
		}
		if x.m, err = manifest.Parse(data); err != nil {
			x.m, x.problem = nil, fmt.Sprintf("%s is invalid:\n%v", manifest.File, err)
		}
	}
	return exps
}

func fetchErrOr(err error) error {
	if err == nil {
		return errors.New("unknown error")
	}
	return err
}

// plan builds what changed and decides which release each experiment runs.
// It also returns every name host.toml still wants, running or not.
func (s *Syncer) plan(st store, exps []*exp) ([]*running, map[string]bool) {
	var out []*running
	seen := map[string]bool{}
	for _, x := range exps {
		if x.problem != "" {
			s.problem(x, x.problem)
			// Keep a previous deployment of this source running.
			if r := s.previous(st, x); r != nil && !seen[r.name] {
				seen[r.name] = true
				out = append(out, r)
			}
			continue
		}
		name := x.entry.Name
		seen[name] = true
		state, err := st.load(name)
		if err != nil {
			s.logf("%s: state unreadable, starting fresh: %v", name, err)
			state = &State{}
		}
		state.Source, state.OriginTree = x.source, x.tree

		if state.PinCommit != "" && state.PinOrigin != x.tree {
			s.logf("%s: %s changed since the rollback; unpinning", name, x.source)
			state.PinCommit, state.PinOrigin = "", ""
		}
		tree, commit := x.tree, x.commit
		if state.PinCommit != "" {
			t, err := s.Git.RevParse(x.entry.Repo, state.PinCommit+":"+x.entry.Path)
			if err != nil {
				s.logf("%s: pinned commit %s unreadable; unpinning: %v", name, state.PinCommit, err)
				state.PinCommit, state.PinOrigin = "", ""
			} else {
				tree, commit = t, state.PinCommit
				s.logf("%s: pinned to %.12s by launch rollback", name, commit)
			}
		}
		target := ReleaseName(tree, s.Toolchains)
		force := exists(st.flag(name, "rebuild"))
		switch {
		case target == state.Failed && !force:
			s.logf("%s: release %s failed its health check before; not retrying (launch rebuild %s to retry)", name, target, name)
			s.notes[name] = fmt.Sprintf("release %s failed its health check; not retrying until its folder changes or launch rebuild", target)
			s.stillProblem(x)
		case target == state.BuildFailed && !force:
			s.logf("%s: release %s failed to build before; not retrying (launch rebuild %s to retry)", name, target, name)
			s.notes[name] = fmt.Sprintf("release %s failed to build; not retrying until its folder changes or launch rebuild", target)
			if state.Refused != "" {
				s.notes[name] = state.Refused
				s.stillProblem(x)
			}
		case force || !exists(filepath.Join(s.releases(name), target)):
			os.Remove(st.flag(name, "rebuild"))
			if err := s.build(x, name, commit, target); err != nil {
				s.logf("%s: %v", name, err)
				s.notes[name] = fmt.Sprintf("release %s failed to build (launch logs --build %s)", target, name)
				s.commitEvent("build-failed", name, x.entry.Repo, commit, "build of %s failed", shortCommit(commit, target))
				state.BuildFailed, state.Refused = target, ""
				// A failed build unit opened its own alert, but here the
				// build itself succeeded, so nothing else will.
				var ref *refusedError
				if errors.As(err, &ref) {
					state.Refused = fmt.Sprintf("release %s refused: %s", target, ref.reason)
					s.notes[name] = state.Refused
					s.problem(x, state.Refused)
				}
			} else {
				state.BuildFailed, state.Refused = "", ""
				if state.Failed == target {
					state.Failed = ""
				}
			}
		}

		if state.BuildFailed != "" && target != state.BuildFailed && exists(filepath.Join(s.releases(name), target)) {
			// The folder moved past the failed build to a release that's
			// already built (typically a revert), so no build runs and the
			// build unit's OnSuccess never closes its issue.
			state.BuildFailed, state.Refused = "", ""
			unit := "launch-build-" + name + ".service"
			s.alert("resolve", unit, fmt.Sprintf("[%s] %s failed", s.Host.Hostname, unit),
				fmt.Sprintf("Resolved: `%s` moved on to release `%s`, which is already built.", name, target))
		}
		r := &running{name: name, entry: x.entry, st: state, commit: commit}
		if exists(filepath.Join(s.releases(name), target)) && target != state.Release && target != state.Failed {
			r.prev = state.Release
			if err := s.swap(name, target); err != nil {
				s.logf("%s: %v", name, err)
			} else {
				r.deployed = true
				s.logf("%s: deploying %s (was %s)", name, target, orNone(r.prev))
				s.commitEvent("deploy", name, x.entry.Repo, commit, "deployed %s", shortCommit(commit, target))
			}
		}
		if !exists(filepath.Join(s.releases(name), "current")) {
			st.save(name, state)
			continue // never built successfully: nothing to run yet
		}
		if r.m, err = s.currentManifest(name); err != nil {
			s.problem(x, fmt.Sprintf("current release unreadable: %v", err))
			continue
		}
		out = append(out, r)
	}
	return out, seen
}

func orNone(s string) string {
	if s == "" {
		return "nothing"
	}
	return s
}

// previous finds an existing deployment of x's source, to keep running
// while x has a problem.
func (s *Syncer) previous(st store, x *exp) *running {
	n := x.entry.Name
	state, err := st.load(n)
	if err != nil || state.Release == "" || !exists(filepath.Join(s.releases(n), "current")) {
		return nil
	}
	m, err := s.currentManifest(n)
	if err != nil {
		return nil
	}
	s.logf("%s: keeping release %s running", n, state.Release)
	return &running{name: n, entry: x.entry, m: m, st: state}
}

func (s *Syncer) currentManifest(name string) (*manifest.Manifest, error) {
	data, err := os.ReadFile(filepath.Join(s.releases(name), "current", manifest.File))
	if err != nil {
		return nil, err
	}
	return manifest.Parse(data)
}

// build exports the tree to a staging directory and runs its build
// command in a transient unit, then moves the result into
// releases/<name>/<release>, read-only and owned by root, so a running
// experiment can't change its own code.
func (s *Syncer) build(x *exp, name, commit, release string) error {
	staging := s.staging(name)
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if err := s.Git.Export(x.entry.Repo, commit, x.entry.Path, staging); err != nil {
		return err
	}
	if err := checkRelease(staging); err != nil {
		return err
	}
	if err := freeze(staging); err != nil { // world-readable for the build user
		return err
	}
	src := staging
	data, err := os.ReadFile(filepath.Join(staging, manifest.File))
	if err != nil {
		return err
	}
	m, err := manifest.Parse(data)
	if err != nil {
		return err
	}
	if m.Build != "" {
		dir := s.buildDir(name)
		s.logf("%s: building %s (journalctl -u launch-build-%s)", name, release, name)
		if err := s.Sys.Build(BuildSpec{Name: name, Staging: staging, Dir: dir, Cmd: m.Build, MemoryMax: BuildMemoryMax, CPUQuota: BuildCPUQuota}); err != nil {
			return err
		}
		src = filepath.Join(dir, "src")
		// Before the move, so a refused build never replaces a release.
		if err := checkRelease(src); err != nil {
			return err
		}
	}
	dst := filepath.Join(s.releases(name), release)
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	if err := freeze(dst); err != nil {
		os.RemoveAll(dst) // plan deploys whatever is there
		return err
	}
	// The whole experiment's releases directory, so it and `current` are
	// labeled too, even if launch-sync just created them (D47).
	return s.Sys.Restorecon(s.releases(name))
}

// freeze makes a release root-owned and read-only to everyone else, while
// readable by the experiment's user and Caddy.
func freeze(dir string) error {
	root := os.Geteuid() == 0
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if root {
			if err := os.Lchown(p, 0, 0); err != nil {
				return err
			}
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode().Perm()&^0o022 | 0o644
		if d.IsDir() || mode&0o100 != 0 {
			mode |= 0o111
		}
		return os.Chmod(p, mode)
	})
}

// swap points releases/<name>/current at release, atomically.
func (s *Syncer) swap(name, release string) error {
	cur := filepath.Join(s.releases(name), "current")
	tmp := cur + ".new"
	os.Remove(tmp)
	if err := os.Symlink(release, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, cur)
}

// apply renders units and routes for everything running, restarts what
// changed, checks health, and rolls back a deploy that fails it.
func (s *Syncer) apply(st store, run []*running, exps []*exp) map[string]int {
	problems := map[string]*exp{}
	for _, x := range exps {
		problems[x.entry.Name] = x
	}
	var runNames []string
	for _, r := range run {
		if r.m.Static == "" {
			runNames = append(runNames, r.name)
		}
	}
	alloc, err := ports.Allocate(runNames, st.ports(), s.Sys.PortBusy)
	if err != nil {
		s.logf("ports: %v", err)
		alloc = map[string]int{}
	}
	st.savePorts(alloc)

	changedUnits, routesChanged := s.render(run, alloc, true)
	if len(changedUnits) > 0 || s.staleDropIns(run) {
		s.systemctl("daemon-reload")
	}
	if routesChanged {
		// Label the routes so Caddy can read them, even if launch-sync
		// created the directory itself (D47).
		if err := s.Sys.Restorecon(s.p(render.CaddyDir)); err != nil {
			s.logf("%v", err)
		}
		s.logf("caddy: routes changed; restarting")
		s.systemctl("restart", "caddy.service")
	}

	for _, r := range run {
		unit := "launch@" + r.name + ".service"
		x := problems[r.name]
		if r.m.Static != "" {
			// Nothing runs, so there's no unit to ask about: asking makes
			// systemd load launch@<name> with no ExecStart= and log
			// "Refusing" (D78). One that ran before was stopped when its
			// drop-in went (staleDropIns).
			s.deployed(st, r, x)
			continue
		}
		restarted := false
		if r.deployed || changedUnits[r.name] || !s.Sys.Active(unit) {
			s.quiet("reset-failed", unit)
			s.systemctl("restart", unit)
			restarted = true
		}
		timeout := SteadyTimeout
		if restarted {
			timeout = DeployTimeout
		}
		if s.Sys.Healthy(alloc[r.name], r.m.Health, timeout) {
			if restarted {
				s.logf("%s: healthy on port %d", r.name, alloc[r.name])
			}
			// Healthy at a sync, after running StableFor without a
			// restart, is what "recovered" means for a long-running unit
			// (D49, D57).
			if since := s.Sys.ActiveSince(unit); !since.IsZero() && time.Since(since) >= StableFor {
				s.alert("recover", unit)
			}
			s.deployed(st, r, x)
			continue
		}
		if !r.deployed {
			s.logf("%s: not healthy (%s on port %d)", r.name, r.m.Health, alloc[r.name])
			s.notes[r.name] = fmt.Sprintf("not healthy: %s on port %d didn't answer 2xx", r.m.Health, alloc[r.name])
			st.save(r.name, r.st)
			continue
		}
		bad := currentRelease(s.releases(r.name))
		r.st.Failed = bad
		msg := fmt.Sprintf("release `%s` didn't answer %s with 2xx within %s", bad, r.m.Health, DeployTimeout)
		if r.prev != "" && exists(filepath.Join(s.releases(r.name), r.prev)) {
			msg += fmt.Sprintf("; rolled back to `%s`", r.prev)
			s.event("rollback", r.name, "%.12s failed its health check; rolled back to %.12s", bad, r.prev)
			s.swap(r.name, r.prev)
			if m, err := s.currentManifest(r.name); err == nil {
				r.m = m
				if changed, _ := s.render([]*running{r}, alloc, false); len(changed) > 0 {
					s.systemctl("daemon-reload")
				}
			}
			s.quiet("reset-failed", unit)
			s.systemctl("restart", unit)
		} else {
			msg += "; there's no earlier release to go back to"
		}
		s.logf("%s: %s", r.name, msg)
		if x == nil {
			entry := r.entry
			entry.Name = r.name // label and issue key come from the entry (D60)
			x = &exp{entry: entry, source: r.st.Source, m: r.m}
		}
		s.problem(x, msg)
		st.save(r.name, r.st)
	}
	return alloc
}

// deployed records a release as running and healthy.
func (s *Syncer) deployed(st store, r *running, x *exp) {
	rel := currentRelease(s.releases(r.name))
	if rel != r.st.Release {
		r.st.Release = rel
		r.st.History = append(without(r.st.History, rel), rel)
	}
	if r.commit != "" && rel == ReleaseName(mustTree(s, r), s.Toolchains) {
		if r.st.Commits == nil {
			r.st.Commits = map[string]string{}
		}
		r.st.Commits[rel] = r.commit
	}
	if x != nil && x.problem == "" {
		if _, open := s.reported[x.problemKey()]; !open {
			s.resolveProblem(x)
		}
	}
	s.prune(r)
	st.save(r.name, r.st)
}

func without(list []string, v string) []string {
	var out []string
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// shortCommit names a release for people: its commit when known, else
// the release.
func shortCommit(commit, release string) string {
	if commit != "" {
		return fmt.Sprintf("%.7s", commit)
	}
	return fmt.Sprintf("%.12s", release)
}

func currentRelease(dir string) string {
	t, _ := os.Readlink(filepath.Join(dir, "current"))
	return t
}

// prune keeps the newest keep_releases releases from history, plus the
// current one.
func (s *Syncer) prune(r *running) {
	keep := map[string]bool{"current": true, r.st.Release: true}
	h := r.st.History
	for i := len(h) - 1; i >= 0 && len(h)-i <= s.Host.Launch.KeepReleases; i-- {
		keep[h[i]] = true
	}
	var hist []string
	for _, rel := range h {
		if keep[rel] {
			hist = append(hist, rel)
		}
	}
	r.st.History = hist
	for rel := range r.st.Commits {
		if !keep[rel] {
			delete(r.st.Commits, rel)
		}
	}
	ents, _ := os.ReadDir(s.releases(r.name))
	for _, e := range ents {
		if !keep[e.Name()] {
			os.RemoveAll(filepath.Join(s.releases(r.name), e.Name()))
		}
	}
}

// render writes each experiment's Caddy site and unit drop-in. A full
// render (every running experiment) also removes routes of experiments no
// longer running. It reports which units' drop-ins changed and whether
// any route did.
func (s *Syncer) render(run []*running, alloc map[string]int, full bool) (map[string]bool, bool) {
	changed := map[string]bool{}
	routes := false
	want := map[string]bool{}
	for _, r := range run {
		files := render.Experiment(s.Host, render.Deployed{Entry: r.entry, Manifest: r.m, Port: alloc[r.name]})
		for _, f := range files {
			path := filepath.Join(s.Root, f.Path)
			want[path] = true
			if old, err := os.ReadFile(path); err == nil && string(old) == f.Content {
				continue
			}
			if err := writeAtomic(path, []byte(f.Content), f.Mode); err != nil {
				s.logf("%s: %v", r.name, err)
				continue
			}
			if strings.HasSuffix(path, ".caddy") {
				routes = true
			} else {
				changed[r.name] = true
			}
		}
	}
	if full {
		caddyDir := s.p(render.CaddyDir)
		ents, _ := os.ReadDir(caddyDir)
		for _, e := range ents {
			p := filepath.Join(caddyDir, e.Name())
			if strings.HasSuffix(e.Name(), ".caddy") && !want[p] {
				os.Remove(p)
				routes = true
			}
		}
	}
	return changed, routes
}

// staleDropIns removes drop-ins of experiments no longer running and
// reports whether it removed any.
func (s *Syncer) staleDropIns(run []*running) bool {
	want := map[string]bool{}
	for _, r := range run {
		if r.m.Static == "" {
			want["launch@"+r.name+".service.d"] = true
		}
	}
	dir := s.p(render.DropInRoot)
	ents, _ := os.ReadDir(dir)
	removed := false
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, "launch@") && strings.HasSuffix(n, ".service.d") && !want[n] {
			// Stop it while its drop-in still defines it: an experiment
			// that became static, or one left over from before (D78).
			unit := strings.TrimSuffix(n, ".d")
			s.quiet("stop", unit)
			s.quiet("reset-failed", unit)
			os.Remove(filepath.Join(dir, n, "50-launch.conf"))
			os.Remove(filepath.Join(dir, n))
			removed = true
		}
	}
	return removed
}

// removeGone stops experiments that are no longer in host.toml. Their data
// in /var/lib/launch/<name> stays until Jason purges it.
func (s *Syncer) removeGone(st store, keep map[string]bool) {
	for _, n := range st.names() {
		if keep[n] {
			continue
		}
		unit := "launch@" + n + ".service"
		s.logf("%s: no longer in host.toml; stopping (data in /var/lib/launch/%s is kept)", n, n)
		s.event("removed", n, "removed from host.toml; stopped (data kept)")
		// Only a unit with a drop-in ever ran: a static experiment has
		// none, and stopping launch@<name> would only make systemd load
		// it and log "Refusing" (D78).
		if s.hasDropIn(unit) {
			s.quiet("stop", unit)
			s.quiet("reset-failed", unit)
		}
		os.RemoveAll(s.releases(n))
		os.RemoveAll(s.buildDir(n))
		st.remove(n)
		s.alert("resolve", unit, fmt.Sprintf("[%s] %s failed", s.Host.Hostname, unit), "Removed from host.toml.")
		s.alert("resolve", "launch-"+n, s.problemTitle(n), "Removed from host.toml.")
	}
}

// hasDropIn says whether launch rendered unit's drop-in, which is what
// defines a launch@<name> service (D46).
func (s *Syncer) hasDropIn(unit string) bool {
	_, err := os.Stat(filepath.Join(s.p(render.DropInRoot), unit+".d"))
	return err == nil
}

func (s *Syncer) problemTitle(label string) string {
	return fmt.Sprintf("[%s] launch: %s can't deploy", s.Host.Hostname, label)
}

// closeStale resolves problem issues opened by an earlier run that this
// run didn't report again.
func (s *Syncer) closeStale(st store) {
	path := filepath.Join(st.dir, "problems.json")
	var prev map[string]string
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &prev)
	}
	for key, title := range prev {
		if _, ok := s.reported[key]; !ok {
			s.alert("resolve", key, title, fmt.Sprintf("Resolved: no longer a problem on %s (fixed, or removed from host.toml).", s.Host.Hostname))
		}
	}
	b, _ := json.MarshalIndent(s.reported, "", "  ")
	writeAtomic(path, append(b, '\n'), 0o600)
}

// stillProblem keeps an already-reported problem open without commenting.
func (s *Syncer) stillProblem(x *exp) {
	s.reported[x.problemKey()] = s.problemTitle(x.label())
}

// problem opens (or comments on) the experiment's deploy issue.
func (s *Syncer) problem(x *exp, msg string) {
	s.logf("%s: %s", x.label(), msg)
	if _, ok := s.notes[x.label()]; !ok {
		first, _, _ := strings.Cut(msg, "\n")
		s.notes[x.label()] = first
	}
	s.reported[x.problemKey()] = s.problemTitle(x.label())
	body := fmt.Sprintf("**%s** (`%s`) can't be deployed on **%s**:\n\n```\n%s\n```\n\nAnything already running keeps running. This issue closes itself when the experiment deploys and passes its health check.\n",
		x.label(), x.source, s.Host.Hostname, msg)
	f, err := os.CreateTemp("", "launch-alert-*")
	if err != nil {
		s.logf("alert: %v", err)
		return
	}
	defer os.Remove(f.Name())
	f.WriteString(body)
	f.Close()
	s.alert("open", x.problemKey(), s.problemTitle(x.label()), f.Name())
}

func (s *Syncer) resolveProblem(x *exp) {
	s.alert("resolve", x.problemKey(), s.problemTitle(x.label()),
		fmt.Sprintf("Recovered: `%s` is deployed and healthy on %s.", x.label(), s.Host.Hostname))
}

func (s *Syncer) alert(args ...string) {
	if err := s.Sys.Alert(args...); err != nil {
		s.logf("%v", err)
	}
}

// quiet runs systemctl for housekeeping whose failure means nothing
// (reset-failed or stop on a unit that isn't loaded).
func (s *Syncer) quiet(args ...string) { s.Sys.Systemctl(args...) }

func (s *Syncer) systemctl(args ...string) {
	if err := s.Sys.Systemctl(args...); err != nil {
		s.logf("%v", err)
	}
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// mustTree is the experiment folder's tree at r's commit, or "".
// sourceRepo is the repo part of an experiment's source
// (github.com/owner/repo[/path][@branch]), for a GitHub commit link; empty
// for repos hosted elsewhere. launch rollback has only the saved source to
// go on: the image's host.toml carries no experiments.
func sourceRepo(source string) string {
	source, _, _ = strings.Cut(source, "@")
	parts := strings.SplitN(source, "/", 4)
	if len(parts) < 3 || parts[0] != "github.com" {
		return ""
	}
	return strings.Join(parts[:3], "/")
}

func mustTree(s *Syncer, r *running) string {
	t, _ := s.Git.RevParse(r.entry.Repo, r.commit+":"+r.entry.Path)
	return t
}

// Rollback pins an experiment to the release before its current one; the
// next sync deploys it. The pin holds until the folder changes on its
// branch. With clear, it removes the pin instead.
func (s *Syncer) Rollback(name string, clear bool) (string, error) {
	unlock, err := Lock(s.StateDir())
	if err != nil {
		return "", err
	}
	defer unlock()
	st := store{s.StateDir()}
	state, err := st.load(name)
	if err != nil {
		return "", err
	}
	if state.Source == "" {
		return "", fmt.Errorf("%s isn't deployed on this box", name)
	}
	if clear {
		if state.PinCommit == "" {
			return "", fmt.Errorf("%s isn't pinned", name)
		}
		state.PinCommit, state.PinOrigin = "", ""
		return "unpinned; the next sync deploys the branch's latest", st.save(name, state)
	}
	i := len(state.History) - 1
	for i >= 0 && state.History[i] != state.Release {
		i--
	}
	if i < 1 {
		return "", fmt.Errorf("%s has no earlier release to roll back to", name)
	}
	prev := state.History[i-1]
	commit := state.Commits[prev]
	if commit == "" {
		return "", fmt.Errorf("don't know which commit %s was built from", prev)
	}
	state.PinCommit, state.PinOrigin = commit, state.OriginTree
	// Drop the release we're leaving from history, so a second rollback
	// steps further back instead of toggling.
	state.History = append(state.History[:i:i], state.History[i+1:]...)
	s.commitEvent("rollback", name, sourceRepo(state.Source), commit, "rolled back to %.7s by launch rollback", commit)
	s.saveActivity(st)
	return fmt.Sprintf("pinned to %s (commit %.12s) until %s changes", prev, commit, state.Source), st.save(name, state)
}

// Rebuild marks an experiment for a fresh build at the next sync, even if
// nothing changed (and even if its last release failed its health check).
func (s *Syncer) Rebuild(name string) error {
	st := store{s.StateDir()}
	state, err := st.load(name)
	if err != nil {
		return err
	}
	if state.Source == "" {
		return fmt.Errorf("%s isn't deployed on this box", name)
	}
	return writeAtomic(st.flag(name, "rebuild"), nil, 0o600)
}
