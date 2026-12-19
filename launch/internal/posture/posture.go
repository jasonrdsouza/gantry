// Package posture is gantry's security posture check (D85): a daily run of
// the small executables in /usr/lib/gantry/posture.d, each of which checks
// one thing about the box against what's known today (weak cryptography,
// a certificate authority about to lose trust, later known
// vulnerabilities) and prints what it found.
//
// The contract for a check, so one is easy to add:
//
//   - It's an executable file in posture.d; its file name is its ID.
//   - Comment lines near the top give `# title: ...` and `# ref: <url>`.
//   - It prints one line per finding: `ok <text>`, `warn <text>` or
//     `FAIL <text>`. A warning may end in `[by YYYY-MM-DD]` (the date it
//     becomes a failure) or `[waiting: <what>]` (nothing to do until that
//     happens, so no clock runs). Other output is ignored; stderr goes to
//     the journal.
//   - It exits 0. A non-zero exit, a timeout (Timeout), or no finding at all is a
//     failure of the check itself.
//   - It reads the inventory ($GANTRY_INVENTORY) and host.toml
//     ($GANTRY_HOST_CONFIG), or probes the box read-only.
//
// Warnings don't open issues; they show on the status page. Each one
// becomes a failure on its date, or Grace after it was first seen, so a
// warning can't be ignored for ever. Failures fail gantry-posture.service,
// which opens an alert issue through the usual path; the next clean run
// closes it.
package posture

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// Dir holds the checks, in the image.
	Dir = "/usr/lib/gantry/posture.d"
	// StateDir holds the inventory, the report and when each finding was
	// first seen. Nothing in it is backed up: it's all derived, and losing
	// it only restarts the warnings' clocks.
	StateDir      = "/var/lib/gantry/posture"
	InventoryFile = "inventory.json"
	ReportFile    = "report.json"
	SeenFile      = "seen.json"
	// Grace is how long a warning without a date stays a warning.
	Grace = 90 * 24 * time.Hour
	// Timeout bounds one check. The vulnerability checks call out to the
	// network once per lockfile or program (D90).
	Timeout = 5 * time.Minute
)

// Levels in the report. Checks print FAIL in capitals, like the drift
// checks, so failures stand out in the journal.
const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
)

// Finding is one line a check printed.
type Finding struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	// By is when a warning becomes a failure: the check's own date, or
	// Grace after Since. Zero for one that's waiting.
	By time.Time `json:"by,omitzero"`
	// Waiting is what a warning waits for before its clock starts.
	Waiting string `json:"waiting,omitempty"`
	// Since is when this finding was first seen (warnings and failures).
	Since time.Time `json:"since,omitzero"`
	// Escalated marks a warning that became a failure on its date.
	Escalated bool `json:"escalated,omitempty"`
}

// Check is one check's result.
type Check struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Ref      string    `json:"ref,omitempty"`
	Findings []Finding `json:"findings"`
	// Error is why the check itself failed (exit status, timeout, no
	// output). It counts as a failure.
	Error string `json:"error,omitempty"`
}

// Report is one run, written to StateDir/report.json.
type Report struct {
	Generated time.Time `json:"generated"`
	Checks    []Check   `json:"checks"`
	OK        int       `json:"ok"`   // checks with only ok findings
	Warn      int       `json:"warn"` // warnings, across all checks
	Fail      int       `json:"fail"` // failures, including checks that broke
}

// Level is the check's worst finding.
func (c Check) Level() string {
	lv := OK
	if c.Error != "" {
		return Fail
	}
	for _, f := range c.Findings {
		switch {
		case f.Level == Fail:
			return Fail
		case f.Level == Warn:
			lv = Warn
		}
	}
	return lv
}

// Run runs every check in dir, in name order, with env added to ours.
func Run(ctx context.Context, dir string, env []string) ([]Check, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Check
	for _, e := range ents {
		name := e.Name()
		if strings.HasPrefix(name, ".") || e.IsDir() {
			continue
		}
		path := filepath.Join(dir, name)
		fi, err := os.Stat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
			continue
		}
		out = append(out, runOne(ctx, path, env))
	}
	return out, nil
}

func runOne(ctx context.Context, path string, env []string) Check {
	c := Check{ID: filepath.Base(path)}
	c.Title, c.Ref = header(path)
	if c.Title == "" {
		c.Title = c.ID
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = 5 * time.Second
	var stdout bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, os.Stderr
	err := cmd.Run()
	c.Findings = Parse(stdout.String())
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		c.Error = fmt.Sprintf("timed out after %s", Timeout)
	case err != nil:
		c.Error = fmt.Sprintf("exited with %v", err)
	case len(c.Findings) == 0:
		c.Error = "printed no ok, warn or FAIL line"
	}
	return c
}

var reHeader = regexp.MustCompile(`^#\s*(title|ref):\s*(.+?)\s*$`)

// header reads `# title:` and `# ref:` from the first 30 lines.
func header(path string) (title, ref string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for i := 0; i < 30 && sc.Scan(); i++ {
		if m := reHeader.FindStringSubmatch(sc.Text()); m != nil {
			if m[1] == "title" && title == "" {
				title = m[2]
			} else if m[1] == "ref" && ref == "" {
				ref = m[2]
			}
		}
	}
	return title, ref
}

var reSuffix = regexp.MustCompile(`\s*\[(?:by (\d{4}-\d{2}-\d{2})|waiting: ([^\]]+))\]\s*$`)

// Parse reads a check's output: ok, warn and FAIL lines, anything else
// ignored.
func Parse(out string) []Finding {
	var fs []Finding
	for _, line := range strings.Split(out, "\n") {
		word, text, _ := strings.Cut(strings.TrimSpace(line), " ")
		var lv string
		switch word {
		case "ok":
			lv = OK
		case "warn":
			lv = Warn
		case "FAIL", "fail":
			lv = Fail
		default:
			continue
		}
		f := Finding{Level: lv, Text: strings.TrimSpace(text)}
		if m := reSuffix.FindStringSubmatchIndex(f.Text); m != nil {
			if m[2] >= 0 {
				if t, err := time.Parse(time.DateOnly, f.Text[m[2]:m[3]]); err == nil {
					f.By = t
				}
			}
			if m[4] >= 0 {
				f.Waiting = strings.TrimSpace(f.Text[m[4]:m[5]])
			}
			f.Text = f.Text[:m[0]]
		}
		if lv != Warn { // dates and waiting only mean something on a warning
			f.By, f.Waiting = time.Time{}, ""
		}
		fs = append(fs, f)
	}
	return fs
}

// Seen maps a finding (check ID and text) to when it was first seen.
type Seen map[string]time.Time

func key(id string, f Finding) string { return id + "\x00" + f.Level + "\x00" + f.Text }

// Judge dates each warning and failure, turns warnings past their date
// into failures, and returns the report and the new Seen (only findings
// still present, so one that goes away and comes back starts again).
func Judge(checks []Check, seen Seen, now time.Time) (Report, Seen) {
	now = now.UTC().Truncate(time.Second)
	next := Seen{}
	r := Report{Generated: now}
	for _, c := range checks {
		for i := range c.Findings {
			f := &c.Findings[i]
			if f.Level == OK {
				continue
			}
			// A warning that escalated keeps its warning's identity, so its
			// first-seen date (and so its deadline) holds.
			k := key(c.ID, Finding{Level: Warn, Text: f.Text})
			if f.Level == Fail {
				k = key(c.ID, *f)
			}
			since, ok := seen[k]
			if !ok {
				since = now
			}
			next[k] = since
			f.Since = since
			if f.Level != Warn {
				continue
			}
			switch {
			case f.Waiting != "":
				f.By = time.Time{}
			case f.By.IsZero():
				f.By = since.Add(Grace)
			}
			if !f.By.IsZero() && !now.Before(f.By) {
				f.Level, f.Escalated = Fail, true
			}
		}
		switch c.Level() {
		case OK:
			r.OK++
		}
		for _, f := range c.Findings {
			switch f.Level {
			case Warn:
				r.Warn++
			case Fail:
				r.Fail++
			}
		}
		if c.Error != "" {
			r.Fail++
		}
		r.Checks = append(r.Checks, c)
	}
	return r, next
}

// Lines is the report for the journal: every warning and failure, then a
// summary.
func (r Report) Lines() string {
	var b strings.Builder
	for _, c := range r.Checks {
		if c.Error != "" {
			fmt.Fprintf(&b, "FAIL %s: the check %s\n", c.ID, c.Error)
		}
		for _, f := range c.Findings {
			switch {
			case f.Level == Fail && f.Escalated:
				fmt.Fprintf(&b, "FAIL %s: %s (a warning since %s, due %s)\n", c.ID, f.Text, f.Since.Format(time.DateOnly), f.By.Format(time.DateOnly))
			case f.Level == Fail:
				fmt.Fprintf(&b, "FAIL %s: %s\n", c.ID, f.Text)
			case f.Level == Warn && f.Waiting != "":
				fmt.Fprintf(&b, "warn %s: %s (waiting: %s)\n", c.ID, f.Text, f.Waiting)
			case f.Level == Warn:
				fmt.Fprintf(&b, "warn %s: %s (fails from %s)\n", c.ID, f.Text, f.By.Format(time.DateOnly))
			}
		}
	}
	fmt.Fprintf(&b, "posture: %d checks, %d passing, %d warning%s, %d failure%s\n",
		len(r.Checks), r.OK, r.Warn, plural(r.Warn), r.Fail, plural(r.Fail))
	return b.String()
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// ReadSeen loads seen.json; a missing or unreadable file is empty.
func ReadSeen(path string) Seen {
	s := Seen{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

// ReadReport loads report.json.
func ReadReport(path string) (*Report, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Report
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// WriteJSON replaces path atomically, world-readable: nothing here is
// secret, and the status page reads the report without privileges.
func WriteJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
