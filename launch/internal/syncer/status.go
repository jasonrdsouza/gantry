package syncer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/history"
	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/status"
)

// StatusPath is the status file under Root.
func (s *Syncer) StatusPath() string { return s.p(status.Path) }

// saveStatus writes the status file, then the login message from it.
func (s *Syncer) saveStatus(st *status.Status) error {
	if err := status.Write(s.StatusPath(), st); err != nil {
		return err
	}
	return status.WriteMotd(s.p(status.MotdPath), st)
}

func (s *Syncer) probe() status.Probe {
	return status.Probe{
		Unit: s.Sys.Unit,
		Healthy: func(port int, path string) bool {
			return s.Sys.Healthy(port, path, SteadyTimeout)
		},
		Caddy:      func() bool { return s.Sys.Active("caddy.service") },
		Disk:       s.Sys.Disk,
		Bootc:      s.Sys.Bootc,
		AlertsRepo: s.Host.Alerts.Repo,
	}
}

// refreshProbe is probe without bootc: the minute refresh keeps the image
// fields the last sync wrote. They change only when an update is staged or
// the box reboots, and launch-sync asks every 10 minutes. bootc status
// under launch-status's NoNewPrivileges can't enter install_t, so bootc
// 1.17 runs its relabel self-test and logs SELinux denials (an AVC and a
// SELINUX_ERR, twice) on every call: about half the journal in a quiet
// hour when it ran every minute (D77).
func (s *Syncer) refreshProbe() status.Probe {
	p := s.probe()
	p.Bootc = func() (status.Bootc, bool) { return status.Bootc{}, false }
	return p
}

// commitURL links a commit on GitHub, for repos hosted there.
func commitURL(repo, commit string) string {
	if commit == "" || !strings.HasPrefix(repo, "github.com/") {
		return ""
	}
	return "https://" + repo + "/commit/" + commit
}

// deployedAt is when the current release went live: when launch-sync last
// swapped the current symlink.
func deployedAt(releases string) time.Time {
	fi, err := os.Lstat(filepath.Join(releases, "current"))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime().UTC().Truncate(time.Second)
}

// writeStatus records this sync's outcome in the status file (D53): what
// runs, from which release, and this run's problems. Live fields are
// filled in by probing, as the minute refresh does.
func (s *Syncer) writeStatus(run []*running, exps []*exp, ports map[string]int, syncErr error) error {
	st := &status.Status{
		Hostname: s.Host.Hostname,
		LogsURL:  "https://" + hostcfg.LogsName + "." + s.Host.Caddy.Domain,
		Sync:     status.Sync{Finished: time.Now().UTC().Truncate(time.Second), OK: syncErr == nil},
	}
	if syncErr != nil {
		st.Sync.Error = syncErr.Error()
	}
	st.Host.ImageMaxAgeDays = s.Host.Updates.MaxImageAgeDays
	feed := s.saveActivity(store{s.StateDir()})
	st.Activity = feed[:min(len(feed), ActivityShow)]
	listed := map[string]bool{}
	for _, r := range run {
		rel := currentRelease(s.releases(r.name))
		st.Experiments = append(st.Experiments, status.Experiment{
			Name:      r.name,
			URL:       "https://" + r.name + "." + s.Host.Caddy.Domain,
			Public:    r.entry.Public,
			Static:    r.m.Static != "",
			Source:    r.st.Source,
			Release:   rel,
			Commit:    r.st.Commits[rel],
			Pinned:    r.st.PinCommit != "",
			Port:      ports[r.name],
			Health:    r.m.Health,
			Problem:   s.notes[r.name],
			CommitURL: commitURL(r.entry.Repo, r.st.Commits[rel]),
			Deployed:  deployedAt(s.releases(r.name)),
		})
		listed[r.name] = true
	}
	for _, x := range exps {
		label := x.label()
		if listed[label] {
			continue
		}
		listed[label] = true
		e := status.Experiment{Name: label, URL: "https://" + label + "." + s.Host.Caddy.Domain,
			Source: x.source, Public: x.entry.Public, State: status.NotDeployed, Problem: s.notes[label]}
		if e.Problem == "" {
			e.Problem = "no release has been built yet"
		}
		st.Experiments = append(st.Experiments, e)
	}
	sort.Slice(st.Experiments, func(i, j int) bool { return st.Experiments[i].Name < st.Experiments[j].Name })
	now := time.Now()
	st.Fill(s.Root, s.probe(), now)
	if f, err := history.Load(s.p(history.Path)); err == nil {
		st.History = f.Summary(now)
	}
	return s.saveStatus(st)
}

// RefreshStatus updates the status file's live fields (launch-status.timer,
// every minute) and records the minute's history. A sync in progress will
// write the whole status file when it finishes, so the refresh doesn't
// write it then, rather than wait or race it; the history is recorded
// regardless, since only the refresh writes it (D75).
func (s *Syncer) RefreshStatus() error {
	now := time.Now()
	// launch-status.service may write only /run/gantry, /run/motd.d and
	// the history; launch's own state stays read-only.
	unlock, err := TryLock(s.StateDir())
	switch {
	case errors.Is(err, ErrBusy) || errors.Is(err, os.ErrNotExist):
		// A sync is running, or none has run yet: history only.
		return s.historyOnly(now)
	case err != nil:
		return err
	}
	defer unlock()
	st, err := status.Read(s.StatusPath())
	if errors.Is(err, os.ErrNotExist) {
		// No sync since boot yet; the first one writes the status file.
		return s.historyOnly(now)
	}
	if err != nil {
		return err
	}
	st.Fill(s.Root, s.refreshProbe(), now)
	histErr := s.recordHistory(st, now)
	if err := s.saveStatus(st); err != nil {
		return err
	}
	return histErr
}

// historyOnly takes the minute's reading into a status of its own, which
// isn't written anywhere: the sync's file is left to the sync.
func (s *Syncer) historyOnly(now time.Time) error {
	st := &status.Status{}
	st.Fill(s.Root, s.refreshProbe(), now)
	return s.recordHistory(st, now)
}

// recordHistory adds this minute to the history file and puts the summary
// in the status (D73). The status is written either way; an error here
// fails launch-status afterwards, so it shows in the journal.
func (s *Syncer) recordHistory(st *status.Status, now time.Time) error {
	path := s.p(history.Path)
	unlock, err := history.Lock(path)
	if err != nil {
		return fmt.Errorf("history: %w", err)
	}
	defer unlock()
	f, err := history.Load(path)
	if err != nil {
		return fmt.Errorf("history: %w", err)
	}
	r := history.Reading{Load: st.Host.Load[0], DiskUsed: st.Host.DiskUsed}
	if st.Host.MemTotal > 0 {
		r.MemUsed = st.Host.MemTotal - min(st.Host.MemAvailable, st.Host.MemTotal)
	}
	// No counters (no default route: the network is down) records the
	// minute without network figures; that's a state, not a failure.
	if n, err := history.ReadNet(s.Root); err == nil {
		r.Net = n
	} else if s.Out != nil {
		fmt.Fprintf(s.Out, "history: no network figures this minute: %v\n", err)
	}
	f.Record(now, r)
	dnsName := hostcfg.PingName + "." + s.Host.Caddy.Domain
	if s.IPCheck != nil && s.IPCheck.Due(f.IP, dnsName, now) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		f.IP = s.IPCheck.Check(ctx, dnsName, now)
		cancel()
	}
	st.History = f.Summary(now)
	if err := history.Save(path, f); err != nil {
		return fmt.Errorf("history: %w", err)
	}
	return nil
}
