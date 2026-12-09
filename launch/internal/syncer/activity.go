package syncer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/status"
)

// The activity feed (D61): what happened on the box, newest first, for the
// status page. It lives with launch's state and is capped, so it stays
// small; losing it (a wiped cache) loses history, never a decision.
const (
	activityFile = "activity.json"
	bootFile     = "boot" // "<boot id> <image>" of the last boot recorded
	// ActivityKeep is how many events the file keeps; ActivityShow how
	// many the status file carries.
	ActivityKeep = 50
	ActivityShow = 20
)

// event records one thing that happened during this run.
func (s *Syncer) event(kind, name, format string, a ...any) {
	s.events = append(s.events, status.Event{
		Time: time.Now().UTC().Truncate(time.Second), Kind: kind, Name: name, Text: fmt.Sprintf(format, a...),
	})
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
