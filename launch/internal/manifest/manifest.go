// Package manifest defines launch.toml, the file in each experiment's
// folder that says how to build and run it. The experiment's repo owns
// this file; the host owns the name, exposure and limits (host.toml), so
// nothing here can make an experiment public, give it more resources or
// take another experiment's name.
package manifest

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// File is the manifest's name in an experiment's folder.
const File = "launch.toml"

// DefaultHealth is the path checked after a deploy when launch.toml
// doesn't set one (D44).
const DefaultHealth = "/healthz"

type Manifest struct {
	// Build runs in the release directory, in a sandboxed transient unit,
	// with /usr/bin/sh -c. Optional: a static site may need no build.
	Build string `toml:"build"`
	// Run starts the service; it must listen on $PORT. Exactly one of Run
	// and Static is set.
	Run string `toml:"run"`
	// Static is a directory, relative to the experiment's folder, that
	// Caddy serves as files instead of running anything.
	Static string `toml:"static"`
	// Health is the path that must answer 2xx after a deploy. Run only.
	Health string `toml:"health"`
	// Env holds non-secret environment variables for Run.
	Env map[string]string `toml:"env"`
	// Secrets names files under /etc/gantry/secrets/<name>/, passed with
	// LoadCredential= and read from $CREDENTIALS_DIRECTORY/<secret>.
	Secrets []string `toml:"secrets"`
}

var (
	reEnv    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	reSecret = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)
	reStatic = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	reHealth = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)
	// Names that look like secrets belong in secrets, not in git (D44).
	reSecretish = regexp.MustCompile(`(?i)(TOKEN|SECRET|PASSWORD|PASSWD|HASH|PRIVATE_KEY|API_KEY)$`)
)

// reservedEnv are set by launch or systemd; an experiment can't override
// them.
var reservedEnv = map[string]bool{
	"PORT": true, "HOST": true, "HOME": true, "PATH": true, "USER": true,
	"LOGNAME": true, "SHELL": true, "STATE_DIRECTORY": true,
	"CREDENTIALS_DIRECTORY": true, "INVOCATION_ID": true,
}

// Parse decodes and validates launch.toml. Like host.toml, unknown keys
// are errors and every problem is reported, not just the first.
func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	md, err := toml.Decode(string(data), &m)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	var errs []string
	for _, k := range md.Undecoded() {
		msg := fmt.Sprintf("%s: unknown key", k)
		if k.String() == "public" {
			msg += " (exposure is the host's decision: set public on the [[experiment]] entry in host.toml)"
		}
		if k.String() == "backup" {
			msg += " (there are no backup commands: every running experiment is stopped for the seconds the nightly tar takes, D63)"
		}
		if k.String() == "name" {
			msg += " (the name is the host's decision: set name on the [[experiment]] entry in host.toml, D60)"
		}
		errs = append(errs, msg)
	}
	if m.Run != "" && m.Health == "" {
		m.Health = DefaultHealth
	}
	errs = append(errs, m.validate()...)
	if len(errs) > 0 {
		sort.Strings(errs)
		return nil, errors.New(strings.Join(errs, "\n"))
	}
	return &m, nil
}

func (m *Manifest) validate() []string {
	var errs []string
	add := func(field, format string, a ...any) {
		errs = append(errs, field+": "+fmt.Sprintf(format, a...))
	}

	switch {
	case m.Run == "" && m.Static == "":
		add("run", "set run (a command listening on $PORT) or static (a directory to serve)")
	case m.Run != "" && m.Static != "":
		add("static", "set run or static, not both")
	}
	if strings.ContainsAny(m.Run, "\n\r") {
		add("run", "must be one line; put multi-step logic in a script in the repo")
	}
	if m.Static != "" {
		if !reStatic.MatchString(m.Static) || path.IsAbs(m.Static) || path.Clean(m.Static) != m.Static || m.Static == ".." || strings.HasPrefix(m.Static, "../") {
			add("static", "%q must be a clean path inside the experiment's folder", m.Static)
		}
		if m.Health != "" {
			add("health", "static experiments have no health check")
		}
		if len(m.Env) > 0 || len(m.Secrets) > 0 {
			add("static", "static experiments run nothing, so env and secrets don't apply")
		}
	}
	if m.Health != "" && !reHealth.MatchString(m.Health) {
		add("health", "%q must be a URL path like /healthz", m.Health)
	}

	for _, k := range sortedKeys(m.Env) {
		f := "env." + k
		switch {
		case !reEnv.MatchString(k):
			add(f, "not a valid environment variable name")
		case reservedEnv[k]:
			add(f, "is set by launch or systemd and can't be overridden")
		case reSecretish.MatchString(k):
			add(f, "looks like a secret; list it under secrets instead, so its value stays out of git")
		}
		if strings.ContainsAny(m.Env[k], "\n\r") {
			add(f, "value must be one line")
		}
	}

	seen := map[string]bool{}
	for i, s := range m.Secrets {
		f := fmt.Sprintf("secrets[%d]", i)
		switch {
		case !reSecret.MatchString(s):
			add(f, "%q must be lowercase letters, digits, '.', '_' or '-'", s)
		case seen[s]:
			add(f, "duplicate secret %q", s)
		}
		seen[s] = true
	}
	return errs
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
