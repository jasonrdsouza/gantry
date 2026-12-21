// Command status serves the box's status page from /run/gantry/status.json,
// the file launch keeps current (D53, D61). It reads the file on every
// request and holds no state of its own.
//
// The page answers "is everything OK?" first: a verdict, then the problems
// behind it, then the details (host, alerts, experiments, activity). The
// judgement (thresholds, what counts as a problem) lives here in Go, in
// view(), so it's tested; page.html is layout only.
package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed page.html posture.html style.html
var files embed.FS

// static is the brand kit's icons (copies of brand/, checked by
// TestBrandCopies), the web manifest and the Space Grotesk font (OFL).
//
//go:embed static
var staticFiles embed.FS

var funcs = template.FuncMap{
	"ago":    ago,
	"bytes":  humanBytes,
	"kernel": kernelVersion,
	"short":  func(s string) string { return s[:min(len(s), 7)] },
	"logs":   logsLink,
	"isUnit": func(key string) bool { return strings.HasSuffix(key, ".service") },
}

var (
	page      = template.Must(template.New("page.html").Funcs(funcs).ParseFS(files, "page.html", "style.html"))
	posturePg = template.Must(template.New("posture.html").Funcs(funcs).ParseFS(files, "posture.html", "style.html"))
)

// logsLink is the log viewer (D79) filtered to one unit; empty without a
// viewer in the status file.
func logsLink(base, unit string) string {
	if base == "" {
		return ""
	}
	return base + "/?" + url.Values{"unit": {unit}}.Encode()
}

// Status mirrors /run/gantry/status.json (launch's internal/status).
type Status struct {
	Hostname  string    `json:"hostname"`
	LogsURL   string    `json:"logs_url"` // the log viewer, D79
	Image     string    `json:"image"`
	Booted    time.Time `json:"booted"`
	Refreshed time.Time `json:"refreshed"`
	Sync      struct {
		Finished time.Time `json:"finished"`
		OK       bool      `json:"ok"`
		Error    string    `json:"error"`
	} `json:"sync"`
	Host struct {
		Fedora          string     `json:"fedora"`
		Kernel          string     `json:"kernel"`
		CPUs            int        `json:"cpus"`
		Load            [3]float64 `json:"load"`
		MemTotal        uint64     `json:"mem_total"`
		MemAvailable    uint64     `json:"mem_available"`
		DiskTotal       uint64     `json:"disk_total"`
		DiskUsed        uint64     `json:"disk_used"`
		ImageBuilt      time.Time  `json:"image_built"`
		Staged          string     `json:"staged"`
		Rollback        string     `json:"rollback"`
	} `json:"host"`
	Experiments []Experiment `json:"experiments"`
	Alerts      []Alert      `json:"alerts"`
	Activity    []Event      `json:"activity"`
	History     *History     `json:"history"`
	Posture     *Posture     `json:"posture"`
}

// Posture is the security posture check's summary (D85).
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
	Ref     string    `json:"ref"`
	Level   string    `json:"level"` // warn or fail
	Text    string    `json:"text"`
	By      time.Time `json:"by"`
	Waiting string    `json:"waiting"`
	Since   time.Time `json:"since"`
}

type Experiment struct {
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Public    bool      `json:"public"`
	Static    bool      `json:"static"`
	Source    string    `json:"source"`
	Release   string    `json:"release"`
	Commit    string    `json:"commit"`
	CommitURL string    `json:"commit_url"`
	Pinned    bool      `json:"pinned"`
	State     string    `json:"state"`
	Healthy   bool      `json:"healthy"`
	Problem   string    `json:"problem"`
	Deployed  time.Time `json:"deployed"`
	Memory    uint64    `json:"memory"`
	MemoryMax uint64    `json:"memory_max"`
	Restarts  int       `json:"restarts"`
}

type Alert struct {
	Key   string    `json:"key"`
	Issue int       `json:"issue"`
	URL   string    `json:"url"`
	Since time.Time `json:"since"`
}

type Event struct {
	Time      time.Time `json:"time"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"` // the experiment; empty for the box's own
	Text      string    `json:"text"`
	Commit    string    `json:"commit"` // as it appears in Text
	CommitURL string    `json:"commit_url"`
	Unit      string    `json:"unit"` // a built-in's run
}

// Levels, worst last. They're also the CSS classes that color things.
const (
	OK   = "ok"
	Warn = "warn"
	Bad  = "bad"
)

func worse(a, b string) string {
	rank := map[string]int{"": 0, OK: 0, Warn: 1, Bad: 2}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// Thresholds for the host meters (percent of capacity).
const (
	WarnPct = 80
	BadPct  = 90
	// StaleAfter is how old the status file may get before the page says
	// so: launch-status refreshes it every minute.
	StaleAfter = 3 * time.Minute
)

// Meter is one bar: a fraction of capacity with a level.
type Meter struct {
	Label  string
	Value  string // e.g. "15.9 of 49.9 GB"
	Pct    int    // 0-100, the bar's width
	Level  string
	Detail string // e.g. "5m 0.12 · 15m 0.08"
	// Chart is its history graph and Caption the line under it (D73).
	Chart   template.HTML
	Caption string
}

// Problem is one line under the verdict, linking to where it shows.
type Problem struct {
	Level  string
	Text   string
	Anchor string
}

// ExpView is an experiment card.
type ExpView struct {
	Experiment
	Level  string
	Status string // healthy, down, static, not deployed, ...
	Mem    *Meter
	Alert  *Alert // its open issue, if any
}

// EventView is one line of the activity feed: the box's own events (a
// boot, an update, a built-in's run) carry the gantry mark, an
// experiment's its name. Text is split around the commit it names, so
// the commit can link to GitHub; a built-in's run links to its log.
type EventView struct {
	Event
	Level         string // the marker's color
	Linked        bool   // Commit is in Text and links to GitHub
	Before, After string // Text either side of Commit; Before is all of it when not Linked
	Log           string
}

// why is what an experiment that isn't OK shows in the problem list: its
// own problem, else a state that isn't healthy (down, failed, not
// deployed), else its memory, else its open alert.
func (ev ExpView) why() string {
	switch {
	case ev.Problem != "":
		return ev.Problem
	case ev.Status != "healthy" && ev.Status != "static":
		return ev.Status
	case ev.Mem != nil && ev.Mem.Level != OK:
		return fmt.Sprintf("memory %d%% of its limit", ev.Mem.Pct)
	case ev.Alert != nil:
		return "open alert: " + ev.Alert.Key
	}
	return ev.Status
}

// View is everything page.html shows.
type View struct {
	S           Status
	Err         error
	Now         time.Time
	Level       string
	Verdict     string
	Problems    []Problem
	Meters      []Meter
	ImageAge    string
	Experiments []ExpView
	Alerts      []Alert
	Activity    []EventView
	Stale       bool
	Net         *NetView
	Posture     *PostureView
}

// PostureView is the Security posture card: failures first, then
// warnings soonest-due first, each saying when (or whether) it fails.
type PostureView struct {
	Posture
	Items []PostureItem
}

type PostureItem struct {
	PostureFinding
	Level string // warn or bad
	When  string // "fails in 12 days", "waiting: ...", "failing"
}

// PostureSoon is when a warning's coming failure reaches the verdict.
const PostureSoon = 14 * 24 * time.Hour

// PostureStale is how old a report can be before the page says so: the
// check runs daily.
const PostureStale = 3 * 24 * time.Hour

// PostureUnit is the posture check's unit: its alert belongs to the card.
const PostureUnit = "gantry-posture.service"

// add puts a problem under the verdict and raises the page's level.
func (v *View) add(level, anchor, format string, a ...any) {
	v.Problems = append(v.Problems, Problem{level, fmt.Sprintf(format, a...), anchor})
	v.Level = worse(v.Level, level)
}

func view(st Status, err error, now time.Time) View {
	v := View{S: st, Err: err, Now: now, Level: OK}
	if err != nil {
		v.Level, v.Verdict = Warn, "No status yet"
		return v
	}

	if !st.Sync.OK {
		v.add(Bad, "top", "last sync failed: %s", firstLine(st.Sync.Error))
	}
	if now.Sub(st.Refreshed) > StaleAfter {
		v.Stale = true
		v.add(Warn, "top", "this status is %s old; launch-status may not be running", ago(now, st.Refreshed))
	}

	// Host meters: load, memory, disk.
	h := st.Host
	if h.CPUs > 0 {
		// Load relative to CPUs: 100% means every CPU busy on average.
		per := h.Load[0] / float64(h.CPUs)
		m := Meter{Label: "Load", Pct: clamp(int(per * 100)), Level: OK,
			Value:  fmt.Sprintf("%.2f on %d CPU%s", h.Load[0], h.CPUs, plural(h.CPUs)),
			Detail: fmt.Sprintf("5 min %.2f · 15 min %.2f", h.Load[1], h.Load[2])}
		switch {
		case per >= 2:
			m.Level = Bad
		case per >= 1:
			m.Level = Warn
		}
		v.Meters = append(v.Meters, m)
		if m.Level != OK {
			v.add(m.Level, "host", "load %.2f on %d CPU%s", h.Load[0], h.CPUs, plural(h.CPUs))
		}
	}
	if h.MemTotal > 0 {
		used := h.MemTotal - min(h.MemAvailable, h.MemTotal)
		m := meter("Memory", used, h.MemTotal)
		m.Value = fmt.Sprintf("%s of %s", humanBytes(used), humanBytes(h.MemTotal))
		v.Meters = append(v.Meters, m)
		if m.Level != OK {
			v.add(m.Level, "host", "memory %d%% used", m.Pct)
		}
	}
	if h.DiskTotal > 0 {
		m := meter("Disk", h.DiskUsed, h.DiskTotal)
		m.Value = fmt.Sprintf("%s of %s", humanBytes(h.DiskUsed), humanBytes(h.DiskTotal))
		m.Detail = "/var: releases, builds, journal and data"
		v.Meters = append(v.Meters, m)
		if m.Level != OK {
			v.add(m.Level, "host", "disk %d%% full", m.Pct)
		}
	}
	// The image's age is shown, not judged: builds skip unchanged
	// images, so an old image can be the right one. An update the box
	// isn't applying is gantry-update-check's alert, which shows below
	// like any other (D35).
	if !h.ImageBuilt.IsZero() {
		v.ImageAge = ago(now, h.ImageBuilt)
	}

	// History graphs on the meters, and the Network card (D73).
	v.histories(st)

	// Alerts, matched to their experiment where they belong to one, so a
	// down experiment and its issue count as one problem.
	v.Alerts = append(v.Alerts, st.Alerts...)
	sort.Slice(v.Alerts, func(i, j int) bool { return v.Alerts[i].Since.Before(v.Alerts[j].Since) })
	owned := map[string]bool{}
	for _, e := range st.Experiments {
		ev := ExpView{Experiment: e, Level: OK, Status: "healthy"}
		for i, a := range v.Alerts {
			if alertFor(a.Key, e.Name) {
				ev.Alert, owned[a.Key] = &v.Alerts[i], true
				break
			}
		}
		switch {
		case e.State == "not deployed":
			ev.Level, ev.Status = Bad, "not deployed"
		case e.Static && e.Healthy:
			ev.Status = "static"
		case !e.Healthy:
			ev.Level, ev.Status = Bad, "down"
			if e.State != "" && e.State != "active" {
				ev.Status = e.State
			}
		case e.Problem != "" || ev.Alert != nil:
			ev.Level = Warn
		}
		if e.MemoryMax > 0 && e.Memory > 0 {
			m := meter("Memory", e.Memory, e.MemoryMax)
			m.Value = fmt.Sprintf("%s of %s", humanBytes(e.Memory), humanBytes(e.MemoryMax))
			ev.Mem = &m
			ev.Level = worse(ev.Level, m.Level)
		}
		if ev.Level != OK {
			v.add(ev.Level, "exp-"+e.Name, "%s: %s", e.Name, firstLine(ev.why()))
		}
		v.Experiments = append(v.Experiments, ev)
	}
	if st.Posture != nil {
		v.posture(*st.Posture, now)
		owned[PostureUnit] = true
	}
	for _, a := range v.Alerts {
		if !owned[a.Key] {
			v.add(Bad, "alerts", "open alert: %s", a.Key)
		}
	}

	for _, e := range st.Activity {
		lv := OK
		switch e.Kind {
		case "build-failed":
			lv = Bad
		case "rollback":
			lv = Warn
		case "boot", "update", "removed", "ran":
			lv = ""
		case "run-failed":
			lv = Bad
		}
		ev := EventView{Event: e, Level: lv, Before: e.Text}
		if b, a, ok := strings.Cut(e.Text, e.Commit); ok && e.Commit != "" && e.CommitURL != "" {
			ev.Linked, ev.Before, ev.After = true, b, a
		}
		if e.Unit != "" {
			ev.Log = logsLink(st.LogsURL, e.Unit)
		}
		v.Activity = append(v.Activity, ev)
	}

	v.Verdict = verdict(v.Problems)
	return v
}

// posture fills the Security posture card and puts on the verdict what
// needs a person now: failures, warnings due within PostureSoon, and a
// report that's stopped updating. Other warnings stay on the card.
func (v *View) posture(p Posture, now time.Time) {
	pv := &PostureView{Posture: p}
	for _, f := range p.Findings {
		it := PostureItem{PostureFinding: f, Level: Warn}
		switch {
		case f.Level == "fail":
			it.Level, it.When = Bad, "failing"
			v.add(Bad, "posture", "security posture: %s", f.Text)
		case f.Waiting != "":
			it.When = "waiting: " + f.Waiting
		case !f.By.IsZero():
			left := f.By.Sub(now)
			it.When = "fails in " + days(left)
			if left <= PostureSoon {
				v.add(Warn, "posture", "security posture: %s (fails in %s)", f.Text, days(left))
			}
		}
		pv.Items = append(pv.Items, it)
	}
	sort.SliceStable(pv.Items, func(i, j int) bool {
		a, b := pv.Items[i], pv.Items[j]
		if a.Level != b.Level {
			return a.Level == Bad
		}
		if (a.Waiting == "") != (b.Waiting == "") {
			return a.Waiting == ""
		}
		return a.By.Before(b.By)
	})
	if age := now.Sub(p.Checked); age > PostureStale {
		v.add(Warn, "posture", "security posture last checked %s ago", ago(now, p.Checked))
	}
	v.Posture = pv
}

// days is a duration in whole days, rounded up, at least one: "1 day",
// "90 days".
func days(d time.Duration) string {
	n := max(1, int(math.Ceil(d.Hours()/24)))
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}

// verdict counts problems (red) and warnings (amber) separately:
// "All good", "2 warnings", "1 problem · 2 warnings".
func verdict(ps []Problem) string {
	var bad, warn int
	for _, p := range ps {
		if p.Level == Bad {
			bad++
		} else {
			warn++
		}
	}
	var parts []string
	if bad > 0 {
		parts = append(parts, fmt.Sprintf("%d problem%s", bad, plural(bad)))
	}
	if warn > 0 {
		parts = append(parts, fmt.Sprintf("%d warning%s", warn, plural(warn)))
	}
	if len(parts) == 0 {
		return "All good"
	}
	return strings.Join(parts, " · ")
}

// kernelVersion shortens 7.3.8-300.fc45.x86_64 to 7.3.8.
func kernelVersion(k string) string {
	v, _, _ := strings.Cut(k, "-")
	return v
}

// alertFor reports whether an alert key (a unit, usually) belongs to the
// experiment: its service, its build, or a launch-sync problem about it.
func alertFor(key, name string) bool {
	return key == "launch@"+name+".service" || key == "launch-build-"+name+".service" || key == "launch-"+name
}

func meter(label string, used, total uint64) Meter {
	pct := clamp(int(float64(used) / float64(total) * 100))
	m := Meter{Label: label, Pct: pct, Level: OK}
	switch {
	case pct >= BadPct:
		m.Level = Bad
	case pct >= WarnPct:
		m.Level = Warn
	}
	return m
}

func clamp(p int) int { return max(0, min(100, p)) }

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func main() {
	file := os.Getenv("STATUS_FILE")
	if file == "" {
		file = "/run/gantry/status.json"
	}
	addr := net.JoinHostPort(os.Getenv("HOST"), os.Getenv("PORT"))
	log.Printf("status: listening on %s, reading %s", addr, file)
	dir := os.Getenv("POSTURE_DIR")
	if dir == "" {
		dir = PostureDir
	}
	log.Fatal(http.ListenAndServe(addr, handler(file, dir, time.Now)))
}

func handler(file, postureDir string, now func() time.Time) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /status.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, file)
	})
	// The posture check's files (D87), for jq and agents; seen.json isn't
	// served (see PostureDir).
	for route, name := range map[string]string{"/posture.json": "report.json", "/inventory.json": "inventory.json"} {
		mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			http.ServeFile(w, r, filepath.Join(postureDir, name))
		})
	}
	mux.HandleFunc("GET /posture", func(w http.ResponseWriter, r *http.Request) {
		var st Status
		readJSON(file, &st)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := posturePg.Execute(w, posturePage(postureDir, st, now())); err != nil {
			log.Printf("render posture: %v", err)
		}
	})
	// Icons, manifest and font: fixed for a release, so browsers may keep
	// them for a day.
	assets, _ := fs.Sub(staticFiles, "static")
	assetServer := http.FileServerFS(assets)
	for _, p := range []string{"/favicon.svg", "/favicon.ico", "/apple-touch-icon.png",
		"/icon-192.png", "/icon-512.png", "/manifest.webmanifest", "/fonts/"} {
		mux.HandleFunc("GET "+p, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=86400")
			if strings.HasSuffix(r.URL.Path, ".webmanifest") {
				w.Header().Set("Content-Type", "application/manifest+json")
			}
			assetServer.ServeHTTP(w, r)
		})
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		var st Status
		b, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(b, &st)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := page.Execute(w, view(st, err, now())); err != nil {
			log.Printf("render: %v", err)
		}
	})
	return mux
}

// ago is the rough time since t: 45s, 12m, 5h 3m, 2d 4h.
func ago(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
}

// humanBytes prints sizes the way people read them: 42 MB, 3.7 GB.
func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	val := float64(n) / float64(div)
	suffix := []string{"KB", "MB", "GB", "TB"}[exp]
	if val >= 100 {
		return fmt.Sprintf("%.0f %s", val, suffix)
	}
	return fmt.Sprintf("%.1f %s", val, suffix)
}
