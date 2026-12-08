package syncer

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// State is what launch-sync remembers about one experiment, in
// /var/cache/launch/state/experiments/<name>.json. All of it is derived: losing it
// costs a rebuild, never a decision (spec: state is split by the systemd
// convention).
type State struct {
	Source string `json:"source"`
	// Release is the deployed release directory name (<tree>-<toolchains>).
	Release string `json:"release,omitempty"`
	// History lists deployed releases, oldest first; rollback steps back.
	History []string `json:"history,omitempty"`
	// Failed is a release that failed its health check; it isn't retried
	// until the folder changes again or `launch rebuild` is run.
	Failed string `json:"failed,omitempty"`
	// BuildFailed is a release whose build failed; like Failed, it isn't
	// rebuilt until the folder (or the toolchains) change, or `launch
	// rebuild`. Its build issue stays open meanwhile.
	BuildFailed string `json:"build_failed,omitempty"`
	// Commits maps each release in History to the commit it was built
	// from, so a pinned release can be rebuilt after a toolchain change.
	Commits map[string]string `json:"commits,omitempty"`
	// Pin holds a rollback: the commit to run, kept until the folder's
	// tree on its branch moves past PinOrigin (or `launch rollback
	// --clear`).
	PinCommit string `json:"pin_commit,omitempty"`
	PinOrigin string `json:"pin_origin,omitempty"`
	// OriginTree is the folder's tree on its branch at the last sync.
	OriginTree string `json:"origin_tree,omitempty"`
}

// store is launch's state directory. launch's own files (ports.json,
// problems.json, activity.json, the last good host.toml, counters, the
// lock) sit at its top; each experiment's files are under experiments/, so
// no experiment name can collide with them (D61).
type store struct{ dir string }

// experimentsDir holds <name>.json and flags such as <name>.rebuild.
const experimentsDir = "experiments"

func (s store) exps() string { return filepath.Join(s.dir, experimentsDir) }

func (s store) path(name string) string { return filepath.Join(s.exps(), name+".json") }

// openStore returns the store, first moving experiment files from the
// flat layout launch used before D61 into experiments/. Callers hold the
// lock.
func (s *Syncer) openStore() store {
	st := store{s.StateDir()}
	if _, err := os.Stat(st.exps()); err == nil {
		return st
	}
	// Files are gathered in experiments.new and published with one
	// rename. A run interrupted part way leaves experiments.new holding
	// some of them; the next run keeps it and moves the rest.
	tmp := st.exps() + ".new"
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return st
	}
	ents, _ := os.ReadDir(st.dir)
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !isExperimentFile(n) {
			continue
		}
		os.Rename(filepath.Join(st.dir, n), filepath.Join(tmp, n))
	}
	os.Rename(tmp, st.exps())
	return st
}

// isExperimentFile reports whether a file at the top of the old flat
// layout belonged to an experiment: <name>.json other than launch's own,
// or a flag like <name>.rebuild.
func isExperimentFile(n string) bool {
	switch n {
	case "ports.json", "problems.json", "activity.json":
		return false
	}
	return strings.HasSuffix(n, ".json") || strings.HasSuffix(n, ".rebuild")
}

func (s store) load(name string) (*State, error) {
	b, err := os.ReadFile(s.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return &State{}, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	return &st, json.Unmarshal(b, &st)
}

func (s store) save(name string, st *State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.exps(), 0o700); err != nil {
		return err
	}
	return writeAtomic(s.path(name), append(b, '\n'), 0o600)
}

func (s store) remove(name string) {
	os.Remove(s.path(name))
	os.Remove(s.flag(name, "rebuild"))
}

// names lists every experiment with a state file.
func (s store) names() []string {
	ents, _ := os.ReadDir(s.exps())
	var out []string
	for _, e := range ents {
		if n, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func (s store) flag(name, kind string) string { return filepath.Join(s.exps(), name+"."+kind) }

func (s store) ports() map[string]int {
	m := map[string]int{}
	if b, err := os.ReadFile(filepath.Join(s.dir, "ports.json")); err == nil {
		json.Unmarshal(b, &m)
	}
	return m
}

func (s store) savePorts(m map[string]int) error {
	b, _ := json.MarshalIndent(m, "", "  ")
	return writeAtomic(filepath.Join(s.dir, "ports.json"), append(b, '\n'), 0o600)
}

// counter is a small persistent count, e.g. consecutive fetch failures.
func (s store) counter(name string) int {
	b, _ := os.ReadFile(filepath.Join(s.dir, name))
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

func (s store) setCounter(name string, n int) {
	p := filepath.Join(s.dir, name)
	if n == 0 {
		os.Remove(p)
		return
	}
	writeAtomic(p, []byte(strconv.Itoa(n)+"\n"), 0o600)
}

// ErrBusy means another launch process holds the lock.
var ErrBusy = errors.New("launch is busy (a sync is running)")

// Lock takes the launch lock: one sync, rollback or rebuild at a time.
func Lock(stateDir string) (unlock func(), err error) { return lock(stateDir, syscall.LOCK_EX) }

// TryLock is Lock without waiting (ErrBusy if it's held), for callers that
// only read launch's state. It opens the lock file read-only and never
// creates it: flock doesn't need write access, so the caller's sandbox
// needn't grant any. A missing lock file returns an os.ErrNotExist error,
// which means no sync has run yet.
func TryLock(stateDir string) (unlock func(), err error) {
	f, err := os.Open(filepath.Join(stateDir, "lock"))
	if err != nil {
		return nil, err
	}
	return flock(f, syscall.LOCK_EX|syscall.LOCK_NB)
}

func lock(stateDir string, how int) (unlock func(), err error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(stateDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return flock(f, how)
}

func flock(f *os.File, how int) (unlock func(), err error) {
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
