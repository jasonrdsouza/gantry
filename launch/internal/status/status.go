// Package status is the box's status file, /run/gantry/status.json (D53):
// one small, world-readable JSON document saying what the box is running
// and whether it's healthy. launch-sync writes it at the end of every
// sync; launch-status.timer refreshes the live parts (uptime, unit states,
// health checks) every minute in between. `launch ls` prints it, and the
// status experiment renders it, without either needing any privilege.
//
// It holds nothing secret: experiment names, sources, ports and states,
// all of which any local process could already learn.
package status

import (
	"bufio"
	"encoding/json"
	"fmt"
	"github.com/jasonrdsouza/gantry/launch/internal/history"
	"github.com/jasonrdsouza/gantry/launch/internal/posture"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Path is where the file lives on the box. /run is fine: it's rewritten
// within a minute of boot, and nothing in it is a record.
const Path = "/run/gantry/status.json"

type Status struct {
	Hostname string `json:"hostname"`
	// Image is IMAGE_VERSION from os-release: <date>.<short sha>.
	Image     string    `json:"image"`
	Booted    time.Time `json:"booted"`
	Refreshed time.Time `json:"refreshed"`
	// Sync is the last finished launch-sync run.
	Sync        Sync         `json:"sync"`
	Host        Host         `json:"host"`
	Experiments []Experiment `json:"experiments"`
	// Alerts are the GitHub issues the box has open (D61).
	Alerts []Alert `json:"alerts"`
	// Activity is recent events, newest first (D61).
	Activity []Event `json:"activity,omitempty"`
	// History is the last 24 hours and 30 days, ready to draw (D73).
	History *history.Summary `json:"history,omitempty"`
	// LogsURL is the log viewer, https://logs.<domain> (D79), for links
	// to a unit's logs.
	LogsURL string `json:"logs_url,omitempty"`
	// Posture is the last security posture run's summary (D85), if any.
	Posture *Posture `json:"posture,omitempty"`
}

// Posture summarizes gantry-posture's report: the counts, and each
// warning and failure with its date.
type Posture struct {
	Checked  time.Time        `json:"checked"`
	Checks   int              `json:"checks"`
	OK       int              `json:"ok"`
	Warn     int              `json:"warn"`
	Fail     int              `json:"fail"`
	Findings []PostureFinding `json:"findings"`
}

type PostureFinding struct {
	Check   string    `json:"check"`
	Title   string    `json:"title"`
	Ref     string    `json:"ref,omitempty"`
	Level   string    `json:"level"` // warn or fail
	Text    string    `json:"text"`
	By      time.Time `json:"by,omitzero"`
	Waiting string    `json:"waiting,omitempty"`
	Since   time.Time `json:"since,omitzero"`
}

// readPosture summarizes report.json; nil if there isn't one yet.
func readPosture(path string) *Posture {
	r, err := posture.ReadReport(path)
	if err != nil {
		return nil
	}
	p := &Posture{Checked: r.Generated, Checks: len(r.Checks), OK: r.OK, Warn: r.Warn, Fail: r.Fail, Findings: []PostureFinding{}}
	for _, c := range r.Checks {
		if c.Error != "" {
			p.Findings = append(p.Findings, PostureFinding{Check: c.ID, Title: c.Title, Ref: c.Ref, Level: posture.Fail, Text: "the check " + c.Error})
		}
		for _, f := range c.Findings {
			if f.Level == posture.OK {
				continue
			}
			p.Findings = append(p.Findings, PostureFinding{Check: c.ID, Title: c.Title, Ref: c.Ref,
				Level: f.Level, Text: f.Text, By: f.By, Waiting: f.Waiting, Since: f.Since})
		}
	}
	return p
}

// Host is a snapshot of the machine, refreshed every minute (D61).
type Host struct {
	Fedora string `json:"fedora,omitempty"` // VERSION_ID
	Kernel string `json:"kernel,omitempty"`
	CPUs   int    `json:"cpus,omitempty"`
	// Load is the 1, 5 and 15 minute load averages.
	Load         [3]float64 `json:"load"`
	MemTotal     uint64     `json:"mem_total,omitempty"`     // bytes
	MemAvailable uint64     `json:"mem_available,omitempty"` // bytes
	// Disk is the filesystem holding /var: releases, builds, the journal
	// and experiment data all live there.
	DiskTotal uint64 `json:"disk_total,omitempty"` // bytes
	DiskUsed  uint64 `json:"disk_used,omitempty"`  // bytes
	// ImageBuilt is when the booted image was built. Its age isn't a
	// staleness signal: builds skip unchanged images, so a quiet week
	// leaves the box correctly on an old one. gantry-update-check
	// watches for a newer :stable that isn't applied (D35).
	ImageBuilt time.Time `json:"image_built,omitempty"`
	// Staged is the image version that boots next, if an update is
	// waiting for a reboot; Rollback is the previous one, if any.
	Staged   string `json:"staged,omitempty"`
	Rollback string `json:"rollback,omitempty"`
}

// Alert is one open issue, from the alert tool's state.
type Alert struct {
	Key   string    `json:"key"` // usually the failed unit
	Issue int       `json:"issue,omitempty"`
	URL   string    `json:"url,omitempty"`
	Since time.Time `json:"since"`
}

// Event is one line of the activity feed.
type Event struct {
	Time time.Time `json:"time"`
	// Kind is deploy, rollback, build-failed or removed (an experiment's);
	// boot or update (the box's image); ran or run-failed (a built-in).
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"` // the experiment, if any
	Text string `json:"text"`
	// Commit is the commit Text names, in short form, and CommitURL its
	// page on GitHub, for repos hosted there.
	Commit    string `json:"commit,omitempty"`
	CommitURL string `json:"commit_url,omitempty"`
	// Unit is the built-in's systemd unit, for a link to its logs.
	Unit string `json:"unit,omitempty"`
}

// Run is a service's last run, as systemd reports it.
type Run struct {
	Start, End time.Time // End is zero while it runs
	Result     string    // success, exit-code, timeout, ...
}

type Sync struct {
	Finished time.Time `json:"finished"`
	OK       bool      `json:"ok"`
	// Error is why the sync itself failed (invalid host.toml, repeated
	// fetch failures). Per-experiment problems are on each experiment.
	Error string `json:"error,omitempty"`
}

type Experiment struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// Domains are the other names it's served at (D111); the posture
	// checks test each one's certificate.
	Domains []string `json:"domains,omitempty"`
	Public  bool     `json:"public"`
	Static  bool     `json:"static,omitempty"`
	Source  string   `json:"source"`
	// Release is the deployed release directory, Commit the commit it was
	// built from (when known).
	Release string `json:"release,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Pinned  bool   `json:"pinned,omitempty"`
	Port    int    `json:"port,omitempty"`
	Health  string `json:"health,omitempty"` // health check path
	// State is the unit's systemd ActiveState (active, failed, ...), or
	// "static" (Caddy serves the files) or "not deployed".
	State   string `json:"state"`
	Healthy bool   `json:"healthy"`
	// Problem is what's wrong, as of the last sync; empty when nothing is.
	Problem string `json:"problem,omitempty"`
	// CommitURL links the commit on GitHub; Deployed is when the current
	// release went live.
	CommitURL string    `json:"commit_url,omitempty"`
	Deployed  time.Time `json:"deployed,omitempty"`
	// Live unit figures, refreshed every minute (D61).
	Memory    uint64    `json:"memory,omitempty"`     // bytes in use
	MemoryMax uint64    `json:"memory_max,omitempty"` // its MemoryMax
	Restarts  int       `json:"restarts"`             // automatic restarts since it last started
	Since     time.Time `json:"since,omitempty"`      // active since
}

// UnitInfo is what systemd reports about one unit.
type UnitInfo struct {
	State     string // ActiveState
	Memory    uint64
	MemoryMax uint64 // 0 if unlimited
	Restarts  int
	Since     time.Time
}

// Bootc is what bootc status reports.
type Bootc struct {
	Built    time.Time
	Staged   string
	Rollback string
}

// NotDeployed is the state of an experiment that has never built.
const NotDeployed = "not deployed"

// Probe asks the host what can't be read from files under root. The real
// one runs systemctl, bootc, statfs and an HTTP request; tests fake it.
type Probe struct {
	Unit    func(unit string) UnitInfo
	Healthy func(port int, path string) bool
	// Caddy reports whether caddy.service is active (static sites).
	Caddy func() bool
	// Disk returns the size and use of the filesystem holding path.
	Disk  func(path string) (total, used uint64, ok bool)
	Bootc func() (Bootc, bool)
	// AlertsRepo is owner/name, for issue links.
	AlertsRepo string
}

// AlertsDir holds one file per open issue, named by its key and holding
// its number (the alert tool's state, D43).
const AlertsDir = "/var/lib/gantry/alerts/open"

// Fill refreshes the live fields: host facts read under root (os-release,
// /proc), open alerts, and each experiment's unit figures and health.
func (s *Status) Fill(root string, p Probe, now time.Time) {
	s.Refreshed = now.UTC().Truncate(time.Second)
	osr := osRelease(filepath.Join(root, "usr/lib/os-release"))
	s.Image = osr["IMAGE_VERSION"]
	if t, ok := BootTime(root, now); ok {
		s.Booted = t
	}
	s.fillHost(root, osr, p)
	s.Alerts = readAlerts(filepath.Join(root, AlertsDir), p.AlertsRepo)
	s.Posture = readPosture(filepath.Join(root, posture.StateDir, posture.ReportFile))
	caddy := p.Caddy()
	for i := range s.Experiments {
		e := &s.Experiments[i]
		switch {
		case e.State == NotDeployed:
			e.Healthy = false
		case e.Static:
			e.State, e.Healthy = "static", caddy
		default:
			u := p.Unit("launch@" + e.Name + ".service")
			e.State, e.Memory, e.MemoryMax, e.Restarts = u.State, u.Memory, u.MemoryMax, u.Restarts
			e.Since = u.Since.UTC()
			e.Healthy = e.State == "active" && p.Healthy(e.Port, e.Health)
		}
	}
}

func (s *Status) fillHost(root string, osr map[string]string, p Probe) {
	h := &s.Host
	h.Fedora = osr["VERSION_ID"]
	if b, err := os.ReadFile(filepath.Join(root, "proc/sys/kernel/osrelease")); err == nil {
		h.Kernel = strings.TrimSpace(string(b))
	}
	h.CPUs = cpus(filepath.Join(root, "proc/stat"))
	if b, err := os.ReadFile(filepath.Join(root, "proc/loadavg")); err == nil {
		f := strings.Fields(string(b))
		for i := 0; i < 3 && i < len(f); i++ {
			h.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	mem := meminfo(filepath.Join(root, "proc/meminfo"))
	h.MemTotal, h.MemAvailable = mem["MemTotal"], mem["MemAvailable"]
	if total, used, ok := p.Disk(filepath.Join(root, "var")); ok {
		h.DiskTotal, h.DiskUsed = total, used
	}
	if b, ok := p.Bootc(); ok {
		h.ImageBuilt, h.Staged, h.Rollback = b.Built.UTC(), b.Staged, b.Rollback
	}
}

// cpus counts the cpuN lines in /proc/stat: the CPUs the kernel schedules
// on, which is what load averages are relative to.
func cpus(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "cpu") && len(l) > 3 && l[3] >= '0' && l[3] <= '9' {
			n++
		}
	}
	return n
}

// meminfo reads /proc/meminfo in bytes.
func meminfo(path string) map[string]uint64 {
	out := map[string]uint64{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		n, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			n *= 1024
		}
		out[k] = n
	}
	return out
}

func readAlerts(dir, repo string) []Alert {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := []Alert{}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		a := Alert{Key: e.Name()}
		if fi, err := e.Info(); err == nil {
			a.Since = fi.ModTime().UTC().Truncate(time.Second)
		}
		if b, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
			a.Issue, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		if a.Issue > 0 && repo != "" {
			a.URL = "https://github.com/" + repo + "/issues/" + strconv.Itoa(a.Issue)
		}
		out = append(out, a)
	}
	return out
}

// ImageVersion is the booted image's IMAGE_VERSION (<date>.<short sha>).
func ImageVersion(root string) string {
	return osRelease(filepath.Join(root, "usr/lib/os-release"))["IMAGE_VERSION"]
}

// BootTime is when the host booted, from /proc/uptime.
func BootTime(root string, now time.Time) (time.Time, bool) {
	up, ok := uptime(filepath.Join(root, "proc/uptime"))
	if !ok {
		return time.Time{}, false
	}
	return now.Add(-up).UTC().Truncate(time.Second), true
}

// Read loads the status file.
func Read(path string) (*Status, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Status
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// MotdPath is the login message. pam_motd (in Fedora's sshd PAM stack)
// prints the files in /run/motd.d at login; it ignores symlinks, so launch
// writes the file there itself (D72).
const MotdPath = "/run/motd.d/gantry"

// ANSI 256-colour codes: the brand's orange for the mark's dot, and the
// status page's state colours.
const (
	ansiBrand = "\x1b[38;5;166m"
	ansiOK    = "\x1b[38;5;35m"
	ansiBad   = "\x1b[38;5;161m"
	ansiDim   = "\x1b[2m"
	ansiReset = "\x1b[0m"
)

// Motd is the login message: the image and host, then plain facts (open
// alerts, healthy experiments, the last sync) with the status page's link.
// The status page has the full verdict; this is what you'd check first.
func Motd(s *Status) string {
	paint := func(code, text string) string { return code + text + ansiReset }
	var facts []string
	switch n := len(s.Alerts); n {
	case 0:
		facts = append(facts, paint(ansiOK, "no open alerts"))
	case 1:
		facts = append(facts, paint(ansiBad, "1 open alert"))
	default:
		facts = append(facts, paint(ansiBad, fmt.Sprintf("%d open alerts", n)))
	}
	deployed, healthy := 0, 0
	var sick []string
	statusURL := ""
	for _, e := range s.Experiments {
		if e.Name == "status" {
			statusURL = e.URL
		}
		if e.State == NotDeployed {
			continue
		}
		deployed++
		if e.Healthy {
			healthy++
		} else {
			sick = append(sick, e.Name)
		}
	}
	if deployed > 0 {
		text := fmt.Sprintf("%d of %d experiments healthy", healthy, deployed)
		if len(sick) > 0 {
			facts = append(facts, paint(ansiBad, text+" ("+strings.Join(sick, ", ")+" not)"))
		} else {
			facts = append(facts, paint(ansiOK, text))
		}
	}
	if !s.Sync.Finished.IsZero() && !s.Sync.OK {
		facts = append(facts, paint(ansiBad, "last sync failed"))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n  %s gantry %s %s %s\n", paint(ansiBrand, "●"), s.Image, paint(ansiDim, "·"), s.Hostname)
	fmt.Fprintf(&b, "    %s\n", strings.Join(facts, paint(ansiDim, " · ")))
	if statusURL != "" {
		fmt.Fprintf(&b, "    %s\n", paint(ansiDim, statusURL))
	}
	b.WriteString("\n")
	return b.String()
}

// WriteMotd replaces the login message atomically, world-readable.
func WriteMotd(path string, s *Status) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFile(path, []byte(Motd(s)))
}

// Write replaces the status file atomically, world-readable.
func Write(path string, s *Status) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(b, '\n'))
}

// writeFile replaces path atomically, world-readable.
func writeFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil { // umask-proof
		return err
	}
	return os.Rename(tmp, path)
}

func osRelease(path string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok {
			out[k] = strings.Trim(v, `"'`)
		}
	}
	return out
}

func uptime(path string) (time.Duration, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0, false
	}
	sec, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(sec * float64(time.Second)), true
}
