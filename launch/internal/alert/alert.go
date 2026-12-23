// Package alert turns unit failures into GitHub issues on the OS repo and
// closes them on recovery (spec: Alerts and logging; D36, D39).
//
// One issue per key (a unit name, or a named condition like token-expiry),
// found by the number remembered when it was opened, falling back to its
// exact title. A repeat failure comments at most once per hour. If GitHub
// can't be reached, the operation is queued on disk and sent, oldest first,
// before anything newer.
//
// State lives under one directory (/var/lib/gantry/alerts):
//
//	open/<key>   an issue is open (or queued) for key; holds its number once known
//	last/<key>   mtime = when we last posted for key (the hourly limit)
//	queue/*.json undelivered operations, named <unix-nanos>-<op>-<key>.json
package alert

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// RateLimit is the minimum gap between posts for the same key.
const RateLimit = time.Hour

// Alerter holds everything an alert operation needs.
type Alerter struct {
	Host  string // hostname, used in issue titles
	State string // state directory
	gh    *github
	Now   func() time.Time
	Log   io.Writer
}

// New returns an Alerter talking to the GitHub API at base.
func New(base, repo, token, host, state string) *Alerter {
	return &Alerter{Host: host, State: state, gh: newGitHub(base, repo, token), Now: time.Now, Log: os.Stderr}
}

type op struct {
	Op    string `json:"op"` // "open" or "resolve"
	Key   string `json:"key"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

func (a *Alerter) logf(format string, args ...any) {
	fmt.Fprintf(a.Log, "alert: "+format+"\n", args...)
}

func (a *Alerter) path(dir, key string) string { return filepath.Join(a.State, dir, key) }

func (a *Alerter) init() error {
	for _, d := range []string{"open", "last", "queue"} {
		if err := os.MkdirAll(filepath.Join(a.State, d), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// UnitTitle is the stable issue title for a failed unit.
func (a *Alerter) UnitTitle(unit string) string { return fmt.Sprintf("[%s] %s failed", a.Host, unit) }

// checkKey refuses a key that isn't a plain file name, since keys name the
// files under State. A backslash is fine: systemd puts them in unit names
// (dev-disk-by\x2dlabel), and refusing one would lose that unit's alert.
func checkKey(key string) error {
	if key == "" || key == "." || key == ".." || strings.Contains(key, "/") {
		return fmt.Errorf("bad alert key %q: it has to be a plain file name", key)
	}
	return nil
}

// Open opens or updates the issue for key. Undelivered operations are
// queued, not returned as errors: an alert is never lost to a network blip.
func (a *Alerter) Open(key, title, body string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	unlock, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return a.send(op{Op: "open", Key: key, Title: title, Body: body})
}

// lock serializes alert processes on this box. Several can run at once
// (a sync's alerts while a unit's gantry-recover@ hook fires), and without it
// two flushes could send the same queued entry, then trip over its
// removal (found on the box, D51).
func (a *Alerter) lock() (func(), error) {
	if err := a.init(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(a.State, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// Resolve closes the issue for key, if one is open. With no open marker it
// does nothing at all, so units that succeed often cost no API calls.
func (a *Alerter) Resolve(key, title, comment string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if err := a.init(); err != nil {
		return err
	}
	if _, err := os.Stat(a.path("open", key)); err != nil {
		return nil
	}
	unlock, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return a.send(op{Op: "resolve", Key: key, Title: title, Body: comment})
}

func (a *Alerter) send(o op) error {
	if err := a.init(); err != nil {
		return err
	}
	// Anything already queued goes first, so a new operation can never
	// overtake an older one (an open must not land after its own resolve).
	if err := a.flush(); err != nil {
		return err
	}
	queued, err := a.queued()
	if err != nil {
		return err
	}
	if len(queued) == 0 {
		err := a.deliver(o, false)
		if err == nil {
			return nil
		}
		if !errors.Is(err, errUndelivered) {
			return err
		}
		a.logf("%v", err)
	}
	return a.enqueue(o)
}

func (a *Alerter) deliver(o op, fromQueue bool) error {
	if o.Op == "open" {
		return a.postOpen(o.Key, o.Title, o.Body, fromQueue)
	}
	return a.postResolve(o.Key, o.Title, o.Body)
}

// findIssue returns the open issue for key, or 0 if there is none. It
// tries the remembered number first: GitHub's issue list lags a
// just-created issue by a few seconds (found on the box, #10).
func (a *Alerter) findIssue(key, title string) (int, error) {
	if n := a.rememberedNumber(key); n > 0 {
		is, err := a.gh.getIssue(n)
		if err != nil {
			return 0, err
		}
		if is.State == "open" && is.Title == title {
			return n, nil
		}
	}
	list, err := a.gh.openIssues()
	if err != nil {
		return 0, err
	}
	for _, is := range list {
		if is.Title == title && is.PullRequest == nil {
			return is.Number, nil
		}
	}
	return 0, nil
}

func (a *Alerter) rememberedNumber(key string) int {
	b, err := os.ReadFile(a.path("open", key))
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

func (a *Alerter) remember(key string, n int) error {
	if err := os.WriteFile(a.path("open", key), []byte(strconv.Itoa(n)+"\n"), 0o600); err != nil {
		return err
	}
	return nil
}

func (a *Alerter) postOpen(key, title, body string, fromQueue bool) error {
	n, err := a.findIssue(key, title)
	if err != nil {
		return err
	}
	last := a.path("last", key)
	if n > 0 {
		// A queued failure is always posted: the limit is for live repeats.
		if st, err := os.Stat(last); err == nil && !fromQueue && a.Now().Sub(st.ModTime()) < RateLimit {
			a.logf("#%d already open and updated within the hour; not commenting again", n)
			return a.remember(key, n)
		}
		if err := a.gh.comment(n, body); err != nil {
			return err
		}
		a.logf("commented on #%d", n)
	} else {
		if n, err = a.gh.createIssue(title, body); err != nil {
			return err
		}
		a.logf("opened #%d: %s", n, title)
	}
	if err := a.remember(key, n); err != nil {
		return err
	}
	now := a.Now()
	if err := os.WriteFile(last, nil, 0o600); err != nil {
		return err
	}
	return os.Chtimes(last, now, now)
}

func (a *Alerter) postResolve(key, title, comment string) error {
	n, err := a.findIssue(key, title)
	if err != nil {
		return err
	}
	if n > 0 {
		if err := a.gh.comment(n, comment); err != nil {
			return err
		}
		if err := a.gh.close(n); err != nil {
			return err
		}
		a.logf("closed #%d", n)
	}
	os.Remove(a.path("open", key))
	os.Remove(a.path("last", key))
	return nil
}

func (a *Alerter) enqueue(o op) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%019d-%s-%s.json", a.Now().UnixNano(), o.Op, o.Key)
	if err := os.WriteFile(filepath.Join(a.State, "queue", name), b, 0o600); err != nil {
		return err
	}
	// Mark the key open (keeping a known number) so its resolve isn't skipped.
	if _, err := os.Stat(a.path("open", o.Key)); err != nil {
		if err := os.WriteFile(a.path("open", o.Key), nil, 0o600); err != nil {
			return err
		}
	}
	a.logf("GitHub unreachable; queued %s for %s", o.Op, o.Key)
	return nil
}

func (a *Alerter) queued() ([]string, error) {
	names, err := filepath.Glob(filepath.Join(a.State, "queue", "*.json"))
	sort.Strings(names) // fixed-width timestamps: lexical order is time order
	return names, err
}

// Flush sends queued operations oldest first, stopping at the first one
// that still can't be delivered.
func (a *Alerter) Flush() error {
	unlock, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return a.flush()
}

func (a *Alerter) flush() error {
	names, err := a.queued()
	if err != nil {
		return err
	}
	for i, name := range names {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		var o op
		if err := json.Unmarshal(b, &o); err != nil {
			a.logf("dropping unreadable queue entry %s: %v", filepath.Base(name), err)
			os.Remove(name)
			continue
		}
		if err := a.deliver(o, true); err != nil {
			if errors.Is(err, errUndelivered) {
				a.logf("still unreachable; %d queued", len(names)-i)
				return nil
			}
			return err
		}
		if err := os.Remove(name); err != nil {
			return err
		}
	}
	return nil
}
