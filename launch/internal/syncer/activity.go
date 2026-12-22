package syncer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/status"
)

// The activity feed (D61): what happened on the box, newest first, for the
// status page. It lives with launch's state and is capped, so it stays
// small; losing it (a wiped cache) loses history, never a decision.
const (
	activityFile = "activity.json"
	bootFile     = "boot"      // "<boot id> <image>" of the last boot recorded
	runsFile     = "runs.json" // each built-in's last run recorded, by unit
	// ActivityKeep is how many events the file keeps; ActivityShow how
	// many the status file carries. Built-ins add about seven a day.
	ActivityKeep = 100
	ActivityShow = 30
)

// Which built-in services the feed shows (D91). The rule: a job that does
// a piece of upkeep and finishes, where a run is news in itself, is
// shown. A unit that would flood the feed (it runs every few minutes) or
// whose work the feed or the page already shows some other way is left
// out, with the reason in LeftOut. Every service in the image is one or
// the other: TestEveryServiceIsClassified fails until a new one is added
// to one list.

// Builtins are the services whose runs the feed shows, and what it calls
// them.
var Builtins = []struct{ Unit, Label string }{
	{"gantry-backup.service", "backup"},
	{"gantry-drift-check.service", "drift check"},
	{"gantry-posture.service", "posture check"},
	{"gantry-update-check.service", "update check"},
	{"bootc-fetch-apply-updates.service", "image update"}, // Fedora's, not in files/
	{"gantry-heartbeat.service", "heartbeat"},
	{"gantry-secrets-check.service", "secrets check"},
}

// LeftOut are the image's services the feed doesn't show, and why.
var LeftOut = map[string]string{
	"launch-sync.service":        "every 10 minutes; its work is the deploys, failed builds, removals and rollbacks already in the feed",
	"launch-status.service":      "every minute; it only refreshes the status file",
	"gantry-alert-flush.service": "every 15 minutes, and does nothing unless alerts are queued",
	"gantry-alert@.service":      "runs when another unit fails; that failure is already a red line, and the Alerts card shows the issue",
	"gantry-recover@.service":    "runs when a failed unit succeeds again; that run is already a line, and the issue closing leaves the Alerts card",
	"launch@.service":            "an experiment's long-running service, never a run that finishes; its health is on its card",
	"gantry-loopback.service":    "loads a fixed firewall rule once at boot, before anything it guards; a failure is an alert",
	// launch-build-<name> is transient (systemd-run), not a file in the
	// image; builds are already "deployed ..." or "build of ... failed".
}

// event records one thing that happened during this run.
func (s *Syncer) event(kind, name, format string, a ...any) {
	s.events = append(s.events, status.Event{
		Time: time.Now().UTC().Truncate(time.Second), Kind: kind, Name: name, Text: fmt.Sprintf(format, a...),
	})
}

// commitEvent records an experiment's event that names a commit, linked
// on GitHub when its repo is there.
func (s *Syncer) commitEvent(kind, name, repo, commit, format string, a ...any) {
	s.event(kind, name, format, a...)
	e := &s.events[len(s.events)-1]
	if commit != "" {
		e.Commit = fmt.Sprintf("%.7s", commit)
		e.CommitURL = commitURL(repo, commit)
	}
}

// noteRuns records each built-in's run that finished since the last sync
// saw it. systemd keeps only the last run of each, and only in this boot;
// launch-sync runs every few minutes and the built-ins at most daily, so
// none is missed in practice.
func (s *Syncer) noteRuns(st store) {
	path := filepath.Join(st.dir, runsFile)
	seen := map[string]int64{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &seen)
	}
	changed := false
	for _, b := range Builtins {
		r, ok := s.Sys.LastRun(b.Unit)
		if !ok || r.End.IsZero() || r.End.Unix() <= seen[b.Unit] {
			continue
		}
		seen[b.Unit], changed = r.End.Unix(), true
		took := r.End.Sub(r.Start).Round(time.Second)
		ev := status.Event{Time: r.End.UTC(), Kind: "ran", Unit: b.Unit, Text: fmt.Sprintf("%s ran in %s", b.Label, took)}
		if r.Result != "success" {
			ev.Kind, ev.Text = "run-failed", fmt.Sprintf("%s failed after %s (%s)", b.Label, took, r.Result)
		}
		s.events = append(s.events, ev)
	}
	if changed {
		if b, err := json.MarshalIndent(seen, "", "  "); err == nil {
			writeAtomic(path, append(b, '\n'), 0o600)
		}
	}
}

// noteBoot records a boot the first time a sync runs in it, and calls it an
// update when the image changed since the last boot recorded.
func (s *Syncer) noteBoot(st store, now time.Time) {
	b, err := os.ReadFile(s.p("/proc/sys/kernel/random/boot_id"))
	if err != nil {
		return
	}
	id := strings.TrimSpace(string(b))
	image := status.ImageVersion(s.Root)
	last, _ := os.ReadFile(filepath.Join(st.dir, bootFile))
	lastID, lastImage, _ := strings.Cut(strings.TrimSpace(string(last)), " ")
	if id == lastID {
		return
	}
	at := now.UTC().Truncate(time.Second)
	if booted, ok := status.BootTime(s.Root, now); ok {
		at = booted
	}
	ev := status.Event{Time: at, Kind: "boot", Text: "booted " + orNone(image)}
	if lastImage != "" && image != lastImage {
		ev = status.Event{Time: at, Kind: "update", Text: fmt.Sprintf("booted new image %s (was %s)", image, lastImage)}
	}
	s.events = append(s.events, ev)
	os.WriteFile(filepath.Join(st.dir, bootFile), []byte(id+" "+image+"\n"), 0o600)
}

// saveActivity adds this run's events to the feed and returns it.
func (s *Syncer) saveActivity(st store) []status.Event {
	path := filepath.Join(st.dir, activityFile)
	var feed []status.Event
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &feed)
	}
	if len(s.events) > 0 {
		var fresh []status.Event
		for i := len(s.events) - 1; i >= 0; i-- {
			fresh = append(fresh, s.events[i])
		}
		feed = append(fresh, feed...)
		// A built-in's run is recorded when a sync notices it, minutes
		// after it finished, so order by when things happened.
		sort.SliceStable(feed, func(i, j int) bool { return feed[i].Time.After(feed[j].Time) })
		if len(feed) > ActivityKeep {
			feed = feed[:ActivityKeep]
		}
		if b, err := json.MarshalIndent(feed, "", "  "); err == nil {
			writeAtomic(path, append(b, '\n'), 0o600)
		}
		s.events = nil
	}
	return feed
}
