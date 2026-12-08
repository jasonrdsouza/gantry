package syncer

import (
	"errors"
	"os"
	"sort"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/status"
)

// StatusPath is the status file under Root.
func (s *Syncer) StatusPath() string { return s.p(status.Path) }

func (s *Syncer) probe() status.Probe {
	return status.Probe{
		UnitState: s.Sys.UnitState,
		Healthy: func(port int, path string) bool {
			return s.Sys.Healthy(port, path, SteadyTimeout)
		},
		Caddy: func() bool { return s.Sys.Active("caddy.service") },
	}
}

// writeStatus records this sync's outcome in the status file (D53): what
// runs, from which release, and this run's problems. Live fields are
// filled in by probing, as the minute refresh does.
func (s *Syncer) writeStatus(run []*running, exps []*exp, ports map[string]int, syncErr error) error {
	st := &status.Status{
		Hostname: s.Host.Hostname,
		Sync:     status.Sync{Finished: time.Now().UTC().Truncate(time.Second), OK: syncErr == nil},
	}
	if syncErr != nil {
		st.Sync.Error = syncErr.Error()
	}
	listed := map[string]bool{}
	for _, r := range run {
		rel := currentRelease(s.releases(r.name))
		st.Experiments = append(st.Experiments, status.Experiment{
			Name:    r.name,
			URL:     "https://" + r.name + "." + s.Host.Caddy.Domain,
			Public:  r.entry.Public,
			Static:  r.m.Static != "",
			Source:  r.st.Source,
			Release: rel,
			Commit:  r.st.Commits[rel],
			Pinned:  r.st.PinCommit != "",
			Port:    ports[r.name],
			Health:  r.m.Health,
			Problem: s.notes[r.name],
		})
		listed[r.name] = true
	}
	for _, x := range exps {
		label := x.label()
		if listed[label] {
			continue
		}
		listed[label] = true
		e := status.Experiment{Name: label, Source: x.source, Public: x.entry.Public, State: status.NotDeployed, Problem: s.notes[label]}
		if x.m != nil {
			e.URL = "https://" + label + "." + s.Host.Caddy.Domain
		}
		if e.Problem == "" {
			e.Problem = "no release has been built yet"
		}
		st.Experiments = append(st.Experiments, e)
	}
	sort.Slice(st.Experiments, func(i, j int) bool { return st.Experiments[i].Name < st.Experiments[j].Name })
	st.Fill(s.Root, s.probe(), time.Now())
	return status.Write(s.StatusPath(), st)
}

// RefreshStatus updates the status file's live fields (launch-status.timer,
// every minute). A sync in progress will write the whole file when it
// finishes, so the refresh skips rather than wait or race it.
func (s *Syncer) RefreshStatus() error {
	// Read-only: launch-status.service may write only /run/gantry.
	unlock, err := TryLock(s.StateDir())
	if errors.Is(err, ErrBusy) || errors.Is(err, os.ErrNotExist) {
		return nil // a sync is running, or none has run yet
	}
	if err != nil {
		return err
	}
	defer unlock()
	st, err := status.Read(s.StatusPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil // no sync since boot yet; the first one writes it
	}
	if err != nil {
		return err
	}
	st.Fill(s.Root, s.probe(), time.Now())
	return status.Write(s.StatusPath(), st)
}
