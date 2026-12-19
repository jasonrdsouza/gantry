package main

// The posture page (/posture) and its files (/posture.json,
// /inventory.json): everything the security posture check knows, in full
// (D85, D87). The main page's card shows only what needs attention; this
// page shows every check, including what passes, and the box's inventory.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PostureDir is where `launch posture --run` writes report.json and
// inventory.json. Experiments can read it (it's world-readable and not
// hidden by the sandbox); seen.json is there too but isn't served: the
// report already carries each finding's first-seen date.
const PostureDir = "/var/lib/gantry/posture"

// Report mirrors report.json (launch's internal/posture).
type Report struct {
	Generated time.Time     `json:"generated"`
	Checks    []ReportCheck `json:"checks"`
	OK        int           `json:"ok"`
	Warn      int           `json:"warn"`
	Fail      int           `json:"fail"`
}

type ReportCheck struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Ref      string          `json:"ref"`
	Findings []ReportFinding `json:"findings"`
	Error    string          `json:"error"`
}

type ReportFinding struct {
	Level     string    `json:"level"` // ok, warn or fail
	Text      string    `json:"text"`
	By        time.Time `json:"by"`
	Waiting   string    `json:"waiting"`
	Since     time.Time `json:"since"`
	Escalated bool      `json:"escalated"`
}

// Inventory mirrors inventory.json (launch's internal/posture).
type Inventory struct {
	Generated   time.Time         `json:"generated"`
	Hostname    string            `json:"hostname"`
	Image       string            `json:"image"`
	Fedora      string            `json:"fedora"`
	Kernel      string            `json:"kernel"`
	Toolchains  map[string]string `json:"toolchains"`
	Packages    []InvPackage      `json:"packages"`
	Binaries    []InvBinary       `json:"binaries"`
	Experiments []InvExperiment   `json:"experiments"`
}

type InvPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Arch    string `json:"arch"`
}

type InvBinary struct {
	Path    string `json:"path"`
	Go      string `json:"go"`
	Main    string `json:"main"`
	Modules []struct {
		Path    string `json:"path"`
		Version string `json:"version"`
	} `json:"modules"`
}

type InvExperiment struct {
	Name      string      `json:"name"`
	Source    string      `json:"source"`
	Commit    string      `json:"commit"`
	Release   string      `json:"release"`
	Dir       string      `json:"dir"`
	Lockfiles []string    `json:"lockfiles"`
	Binaries  []InvBinary `json:"binaries"`
}

// PosturePage is everything posture.html shows.
type PosturePage struct {
	Now      time.Time
	Hostname string
	LogsURL  string
	R        *Report
	Level    string
	Verdict  string
	Checks   []CheckView
	Inv      *Inventory
	Gantry   []ProgView
	Exps     []ExpInvView
}

type CheckView struct {
	ReportCheck
	Level string // ok, warn or bad
	Count string // "4 ok", "1 warning", "1 failure · 2 warnings"
	Items []FindingView
}

type FindingView struct {
	ReportFinding
	Level string // ok, warn or bad
	When  string // "fails in 12 days (2027-03-15)", "waiting: ...", "failing"
}

// ProgView is a Go program: its path (relative to its release, for an
// experiment's), its Go version, and whether that's older than the
// image's (what the stale-builds check warns about).
type ProgView struct {
	InvBinary
	Shown string
	Stale bool
}

type ExpInvView struct {
	InvExperiment
	CommitURL string
	Locks     []string
	Progs     []ProgView
}

// readJSON fills v from a file; ok is false when the file is missing or
// unreadable.
func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

func posturePage(dir string, st Status, now time.Time) PosturePage {
	p := PosturePage{Now: now, Hostname: st.Hostname, LogsURL: st.LogsURL}
	var r Report
	if readJSON(filepath.Join(dir, "report.json"), &r) {
		p.R = &r
		p.judge()
	}
	var inv Inventory
	if readJSON(filepath.Join(dir, "inventory.json"), &inv) {
		p.Inv = &inv
		if p.Hostname == "" {
			p.Hostname = inv.Hostname
		}
		goNow := inv.Toolchains["go"]
		for _, b := range inv.Binaries {
			p.Gantry = append(p.Gantry, prog(b, "", goNow))
		}
		for _, e := range inv.Experiments {
			x := ExpInvView{InvExperiment: e, CommitURL: commitURL(e.Source, e.Commit)}
			for _, l := range e.Lockfiles {
				x.Locks = append(x.Locks, strings.TrimPrefix(l, e.Dir+"/"))
			}
			for _, b := range e.Binaries {
				x.Progs = append(x.Progs, prog(b, e.Dir, goNow))
			}
			p.Exps = append(p.Exps, x)
		}
	}
	return p
}

// judge sorts the checks worst first (failing, warning, passing; by ID
// within each) and words each finding's deadline.
func (p *PosturePage) judge() {
	for _, c := range p.R.Checks {
		cv := CheckView{ReportCheck: c, Level: OK}
		var ok, warn, fail int
		if c.Error != "" {
			cv.Level, fail = Bad, 1
		}
		for _, f := range c.Findings {
			fv := FindingView{ReportFinding: f, Level: OK}
			switch f.Level {
			case "fail":
				fail++
				fv.Level, fv.When = Bad, "failing"
				if f.Escalated {
					fv.When = fmt.Sprintf("failing since %s (a warning from %s)", f.By.Format(time.DateOnly), f.Since.Format(time.DateOnly))
				}
			case "warn":
				warn++
				fv.Level = Warn
				switch {
				case f.Waiting != "":
					fv.When = "waiting: " + f.Waiting
				case !f.By.IsZero():
					fv.When = fmt.Sprintf("fails in %s (%s)", days(f.By.Sub(p.Now)), f.By.Format(time.DateOnly))
				}
			default:
				ok++
			}
			cv.Level = worse(cv.Level, fv.Level)
			cv.Items = append(cv.Items, fv)
		}
		var parts []string
		if fail > 0 {
			parts = append(parts, fmt.Sprintf("%d failure%s", fail, plural(fail)))
		}
		if warn > 0 {
			parts = append(parts, fmt.Sprintf("%d warning%s", warn, plural(warn)))
		}
		if len(parts) == 0 {
			parts = append(parts, fmt.Sprintf("%d ok", ok))
		}
		cv.Count = strings.Join(parts, " · ")
		p.Checks = append(p.Checks, cv)
	}
	rank := map[string]int{Bad: 0, Warn: 1, OK: 2}
	sort.SliceStable(p.Checks, func(i, j int) bool {
		a, b := p.Checks[i], p.Checks[j]
		if a.Level != b.Level {
			return rank[a.Level] < rank[b.Level]
		}
		return a.ID < b.ID
	})
	p.Level = OK
	switch {
	case p.R.Fail > 0:
		p.Level, p.Verdict = Bad, fmt.Sprintf("%d failure%s", p.R.Fail, plural(p.R.Fail))
	case p.R.Warn > 0:
		p.Level, p.Verdict = Warn, fmt.Sprintf("%d warning%s", p.R.Warn, plural(p.R.Warn))
	default:
		p.Verdict = "Every check passes"
	}
}

func prog(b InvBinary, dir, goNow string) ProgView {
	v := ProgView{InvBinary: b, Shown: b.Path}
	if dir != "" {
		v.Shown = strings.TrimPrefix(b.Path, dir+"/")
	}
	v.Stale = goNow != "" && olderGo(strings.TrimPrefix(strings.Fields(b.Go + " ")[0], "go"), goNow)
	return v
}

// olderGo reports whether Go version a (1.26.3) is older than b (1.27.5).
func olderGo(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(as), len(bs)); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// commitURL links a commit for a github.com source
// (github.com/owner/repo[/path][@branch]); empty otherwise.
func commitURL(source, commit string) string {
	rest, ok := strings.CutPrefix(source, "github.com/")
	if !ok || commit == "" {
		return ""
	}
	rest, _, _ = strings.Cut(rest, "@")
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		return ""
	}
	return "https://github.com/" + parts[0] + "/" + parts[1] + "/commit/" + commit
}
