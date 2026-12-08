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
	Experiments []Experiment `json:"experiments"`
}

type Sync struct {
	Finished time.Time `json:"finished"`
	OK       bool      `json:"ok"`
	// Error is why the sync itself failed (invalid host.toml, repeated
	// fetch failures). Per-experiment problems are on each experiment.
	Error string `json:"error,omitempty"`
}

type Experiment struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Public bool   `json:"public"`
	Static bool   `json:"static,omitempty"`
	Source string `json:"source"`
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
}

// NotDeployed is the state of an experiment that has never built.
const NotDeployed = "not deployed"

// Probe asks the host about one experiment. The real one runs systemctl
// and an HTTP request; tests fake it.
type Probe struct {
	UnitState func(unit string) string
	Healthy   func(port int, path string) bool
	// Caddy reports whether caddy.service is active (static sites).
	Caddy func() bool
}

// Fill refreshes the live fields: host facts read under root (os-release,
// /proc/uptime) and each experiment's unit state and health.
func (s *Status) Fill(root string, p Probe, now time.Time) {
	s.Refreshed = now.UTC().Truncate(time.Second)
	s.Image = osRelease(filepath.Join(root, "usr/lib/os-release"))["IMAGE_VERSION"]
	if up, ok := uptime(filepath.Join(root, "proc/uptime")); ok {
		s.Booted = now.Add(-up).UTC().Truncate(time.Second)
	}
	caddy := p.Caddy()
	for i := range s.Experiments {
		e := &s.Experiments[i]
		switch {
		case e.State == NotDeployed:
			e.Healthy = false
		case e.Static:
			e.State, e.Healthy = "static", caddy
		default:
			e.State = p.UnitState("launch@" + e.Name + ".service")
			e.Healthy = e.State == "active" && p.Healthy(e.Port, e.Health)
		}
	}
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

// Write replaces the status file atomically, world-readable.
func Write(path string, s *Status) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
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
