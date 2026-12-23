// Package hostcfg defines host.toml, the desired state of a gantry box, and
// validates it. The same code runs in CI, in the image build, on the box
// before it applies a config, and on Jason's laptop, so they never disagree
// about what is valid.
package hostcfg

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // validate timezones without depending on the host's zoneinfo

	"github.com/BurntSushi/toml"
	"golang.org/x/crypto/ssh"
)

// SecretsDir is where every *_file key must point. Secrets are referenced by
// path, never by value.
const SecretsDir = "/etc/gantry/secrets/"

type Host struct {
	Hostname    string       `toml:"hostname"`
	Timezone    string       `toml:"timezone"`
	Admin       Admin        `toml:"admin"`
	Updates     Updates      `toml:"updates"`
	Caddy       Caddy        `toml:"caddy"`
	Firewall    Firewall     `toml:"firewall"`
	Logs        Logs         `toml:"logs"`
	Backup      Backup       `toml:"backup"`
	Drift       Drift        `toml:"drift"`
	Alerts      Alerts       `toml:"alerts"`
	Launch      Launch       `toml:"launch"`
	Experiments []Experiment `toml:"experiment,omitempty"`
}

type Admin struct {
	User    string   `toml:"user"`
	SSHKeys []string `toml:"ssh_keys"`
}

type Updates struct {
	Image           string `toml:"image"`
	RebootWindow    string `toml:"reboot_window"`
	MaxImageAgeDays int    `toml:"max_image_age_days"`
}

type Caddy struct {
	Domain          string `toml:"domain"`
	PrivateUser     string `toml:"private_user"`
	PrivateHashFile string `toml:"private_hash_file"`
}

type Firewall struct {
	PublicPorts []int    `toml:"public_ports"`
	SSHFrom     []string `toml:"ssh_from"`
}

type Logs struct {
	MaxUse       string `toml:"max_use"`
	MaxRetention string `toml:"max_retention"`
}

type Backup struct {
	Bucket          string   `toml:"bucket"`
	Schedule        string   `toml:"schedule"`
	AgeRecipient    string   `toml:"age_recipient"`
	Paths           []string `toml:"paths"`
	Logs            bool     `toml:"logs"`
	CredentialsFile string   `toml:"credentials_file"`
}

type Drift struct {
	Schedule  string   `toml:"schedule"`
	EtcAllow  []string `toml:"etc_allow"`
	VarAllow  []string `toml:"var_allow"`
	HomeAllow []string `toml:"home_allow"`
}

type Alerts struct {
	Repo      string `toml:"repo"`
	TokenFile string `toml:"token_file"`
}

type Launch struct {
	SyncInterval  string `toml:"sync_interval"`
	KeepReleases  int    `toml:"keep_releases"`
	RepoTokenFile string `toml:"repo_token_file"`
	MemoryMax     string `toml:"memory_max"`
	CPUQuota      string `toml:"cpu_quota"`
}

// MaxName keeps launch-<name> within the 31-character limit for user names
// (DynamicUser), and the hostname label comfortably short.
const MaxName = 24

// PingName is the site Caddy serves itself (ping.<domain>, D52), so no
// experiment can take it.
const PingName = "ping"

// LogsName is the log viewer's site (logs.<domain>, D79), also Caddy's own.
const LogsName = "logs"

type Experiment struct {
	// Name is this box's name for the experiment (D60): the subdomain
	// (<name>.<domain>), the unit (launch@<name>), the dynamic user
	// (launch-<name>) and the data directory (/var/lib/launch/<name>).
	Name      string `toml:"name"`
	Repo      string `toml:"repo"`
	Path      string `toml:"path,omitempty"`
	Branch    string `toml:"branch,omitempty"`
	Public    bool   `toml:"public"`
	MemoryMax string `toml:"memory_max,omitempty"`
	CPUQuota  string `toml:"cpu_quota,omitempty"`
	// Domains are more names Caddy serves this experiment at, besides
	// <name>.<domain>, e.g. an address it had before it moved here
	// (D111). Each one's DNS has to point at the box.
	Domains []string `toml:"domains,omitempty"`
	// ReadPaths are paths on the box mounted read-only into the
	// experiment's sandbox, which otherwise hides the box's own state
	// (the status page reads /run/gantry; D97). Validated against
	// ProtectedPaths.
	ReadPaths []string `toml:"read_paths,omitempty"`
}

// Source names where an experiment comes from, in messages and logs:
// repo/path@branch, or repo@branch at a repo's root. Repos are always
// host/owner/name, so the path needs no separator of its own.
func (e Experiment) Source() string {
	s := e.Repo
	if e.Path != "" {
		s += "/" + e.Path
	}
	if e.Branch != "" {
		s += "@" + e.Branch
	}
	return s
}

// required lists every key host.toml must set explicitly. Keys whose empty
// value is meaningful (reboot_window = "", logs = false) are still required,
// so the file always states the choice instead of inheriting a zero value.
var required = [][]string{
	{"hostname"}, {"timezone"},
	{"admin", "user"}, {"admin", "ssh_keys"},
	{"updates", "image"}, {"updates", "reboot_window"}, {"updates", "max_image_age_days"},
	{"caddy", "domain"}, {"caddy", "private_user"}, {"caddy", "private_hash_file"},
	{"firewall", "public_ports"}, {"firewall", "ssh_from"},
	{"logs", "max_use"}, {"logs", "max_retention"},
	{"backup", "bucket"}, {"backup", "schedule"}, {"backup", "age_recipient"},
	{"backup", "paths"}, {"backup", "logs"}, {"backup", "credentials_file"},
	{"drift", "schedule"}, {"drift", "etc_allow"}, {"drift", "var_allow"}, {"drift", "home_allow"},
	{"alerts", "repo"}, {"alerts", "token_file"},
	{"launch", "sync_interval"}, {"launch", "keep_releases"}, {"launch", "repo_token_file"},
	{"launch", "memory_max"}, {"launch", "cpu_quota"},
}

// Parse decodes and validates host.toml. On failure the error lists every
// problem found, one per line, not just the first.
func Parse(data []byte) (*Host, error) {
	var h Host
	md, err := toml.Decode(string(data), &h)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	var errs []string
	for _, k := range md.Undecoded() {
		errs = append(errs, fmt.Sprintf("%s: unknown key", k))
	}
	for _, k := range required {
		if !md.IsDefined(k...) {
			errs = append(errs, fmt.Sprintf("%s: required", strings.Join(k, ".")))
		}
	}
	for i := range h.Experiments {
		if h.Experiments[i].Branch == "" {
			h.Experiments[i].Branch = "main"
		}
	}
	errs = append(errs, h.validate()...)
	if len(errs) > 0 {
		return nil, errors.New(strings.Join(errs, "\n"))
	}
	return &h, nil
}

// HostConfig renders the host-level config: everything except the
// [[experiment]] entries. This is what goes into the image at
// /usr/share/gantry/host.toml and into the build fingerprint, so adding an
// experiment never rebuilds the image or reboots the box.
func (h *Host) HostConfig() ([]byte, error) {
	c := *h
	c.Experiments = nil
	var b bytes.Buffer
	b.WriteString("# Rendered from host.toml at image build, without [[experiment]] entries.\n# Do not edit: change host.toml in git.\n")
	if err := toml.NewEncoder(&b).Encode(c); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

var (
	reHostname = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	reUser     = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	reImage    = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+:[A-Za-z0-9._-]{1,128}$`)
	reClock    = `([01][0-9]|2[0-3]):[0-5][0-9]`
	reTime     = regexp.MustCompile(`^` + reClock + `$`)
	reWindow   = regexp.MustCompile(`^` + reClock + `-` + reClock + `$`)
	reDomain   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	reSize     = regexp.MustCompile(`^[0-9]+[KMGT]?$`)
	reTimespan = regexp.MustCompile(`^[0-9]+(us|ms|s|sec|m|min|h|hr|d|day|w|week|M|month|y|year)?$`)
	reBucket   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$`)
	reAge      = regexp.MustCompile(`^age1[02-9ac-hj-np-z]{58}$`)
	// A post-quantum hybrid (ML-KEM-768 + X25519) recipient, from
	// `age-keygen -pq` (age 1.3): about 1,950 characters (D85).
	reAgePQ      = regexp.MustCompile(`^age1pq1[02-9ac-hj-np-z]{1000,}$`)
	reRepo       = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)
	reGitRepo    = regexp.MustCompile(`^[a-z0-9.-]+\.[a-z]+/[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	reBranch     = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	reName       = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)
	reCPU        = regexp.MustCompile(`^[1-9][0-9]*%$`)
	reCalendarOK = regexp.MustCompile(`^[A-Za-z0-9 *:.,/~-]+$`)
)

func (h *Host) validate() []string {
	var errs []string
	add := func(field, format string, a ...any) {
		errs = append(errs, field+": "+fmt.Sprintf(format, a...))
	}

	if !reHostname.MatchString(h.Hostname) {
		add("hostname", "%q is not a valid hostname (lowercase letters, digits, hyphens)", h.Hostname)
	}
	if h.Timezone == "" {
		add("timezone", "required")
	} else if _, err := time.LoadLocation(h.Timezone); err != nil {
		add("timezone", "%q is not a known IANA timezone", h.Timezone)
	}

	// [admin]: CI refuses to build without a usable key (lockout safety).
	if !reUser.MatchString(h.Admin.User) || h.Admin.User == "root" {
		add("admin.user", "%q is not a valid non-root username", h.Admin.User)
	}
	if len(h.Admin.SSHKeys) == 0 {
		add("admin.ssh_keys", "at least one public key is required (lockout safety)")
	}
	seenKey := map[string]bool{}
	for i, k := range h.Admin.SSHKeys {
		f := fmt.Sprintf("admin.ssh_keys[%d]", i)
		if strings.Contains(k, "PRIVATE KEY") {
			add(f, "looks like a private key; only public keys belong here")
			continue
		}
		pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k))
		if err != nil {
			add(f, "not a valid SSH public key: %v", err)
			continue
		}
		fp := ssh.FingerprintSHA256(pk)
		if seenKey[fp] {
			add(f, "duplicate key %s", fp)
		}
		seenKey[fp] = true
	}

	// [updates]
	if !reImage.MatchString(h.Updates.Image) {
		add("updates.image", "%q must be a registry image reference with an explicit tag", h.Updates.Image)
	}
	if w := h.Updates.RebootWindow; w != "" {
		if !reWindow.MatchString(w) {
			add("updates.reboot_window", "%q must be empty or HH:MM-HH:MM", w)
		} else if a, b, _ := strings.Cut(w, "-"); a == b {
			add("updates.reboot_window", "%q is an empty window", w)
		}
	}
	if h.Updates.MaxImageAgeDays < 1 {
		add("updates.max_image_age_days", "must be at least 1")
	}

	// [caddy]
	if !reDomain.MatchString(h.Caddy.Domain) {
		add("caddy.domain", "%q is not a valid domain", h.Caddy.Domain)
	}
	if !reUser.MatchString(h.Caddy.PrivateUser) {
		add("caddy.private_user", "%q is not a valid basic auth username", h.Caddy.PrivateUser)
	}
	errs = append(errs, secretPath("caddy.private_hash_file", h.Caddy.PrivateHashFile, false)...)

	// [firewall]: SSH is never public (a v1 non-goal), so it's refused both as
	// a public port and as an any-address source.
	seenPort := map[int]bool{}
	for _, p := range h.Firewall.PublicPorts {
		switch {
		case p < 1 || p > 65535:
			add("firewall.public_ports", "%d is not a valid port", p)
		case p == 22:
			add("firewall.public_ports", "22 must not be public; SSH is allowed only from ssh_from")
		case seenPort[p]:
			add("firewall.public_ports", "duplicate port %d", p)
		}
		seenPort[p] = true
	}
	if len(h.Firewall.SSHFrom) == 0 {
		add("firewall.ssh_from", "at least one source is required (lockout safety)")
	}
	for i, s := range h.Firewall.SSHFrom {
		f := fmt.Sprintf("firewall.ssh_from[%d]", i)
		p, err := netip.ParsePrefix(s)
		switch {
		case err != nil:
			add(f, "%q is not a CIDR prefix (e.g. 203.0.113.7/32)", s)
		case p.Masked() != p:
			add(f, "%q has host bits set; did you mean %s?", s, p.Masked())
		case p.Bits() == 0:
			add(f, "%q would allow SSH from anywhere", s)
		}
	}

	// [logs]
	if !reSize.MatchString(h.Logs.MaxUse) {
		add("logs.max_use", "%q must be a size like 2G", h.Logs.MaxUse)
	}
	if !reTimespan.MatchString(h.Logs.MaxRetention) {
		add("logs.max_retention", "%q must be a systemd timespan like 30day", h.Logs.MaxRetention)
	}

	// [backup]
	if strings.HasPrefix(h.Backup.Bucket, "gs://") {
		add("backup.bucket", "use the bare bucket name, without gs://")
	} else if !reBucket.MatchString(h.Backup.Bucket) {
		add("backup.bucket", "%q is not a valid bucket name", h.Backup.Bucket)
	}
	if !reTime.MatchString(h.Backup.Schedule) {
		add("backup.schedule", "%q must be HH:MM", h.Backup.Schedule)
	}
	if strings.HasPrefix(h.Backup.AgeRecipient, "AGE-SECRET-KEY") {
		add("backup.age_recipient", "this is an age private key; only the public recipient belongs here")
	} else if !reAge.MatchString(h.Backup.AgeRecipient) && !reAgePQ.MatchString(h.Backup.AgeRecipient) {
		add("backup.age_recipient", "%q is not an age public key (age1...)", h.Backup.AgeRecipient)
	}
	for i, p := range h.Backup.Paths {
		if !isCleanAbs(p) {
			add(fmt.Sprintf("backup.paths[%d]", i), "%q must be a clean absolute path", p)
		}
	}
	errs = append(errs, secretPath("backup.credentials_file", h.Backup.CredentialsFile, false)...)

	// [drift]
	if h.Drift.Schedule == "" || !reCalendarOK.MatchString(h.Drift.Schedule) {
		add("drift.schedule", "%q must be a systemd calendar expression like daily", h.Drift.Schedule)
	}
	for i, p := range h.Drift.EtcAllow {
		if !strings.HasPrefix(p, "/etc/") {
			add(fmt.Sprintf("drift.etc_allow[%d]", i), "%q must be under /etc/", p)
		}
	}
	for i, p := range h.Drift.VarAllow {
		if !strings.HasPrefix(p, "/var/lib/") && !strings.HasPrefix(p, "/var/cache/") {
			add(fmt.Sprintf("drift.var_allow[%d]", i), "%q must be under /var/lib/ or /var/cache/", p)
		}
	}
	for i, p := range h.Drift.HomeAllow {
		if p == "" || path.IsAbs(p) || path.Clean(p) != p || strings.HasPrefix(p, "..") {
			add(fmt.Sprintf("drift.home_allow[%d]", i), "%q must be a clean path relative to the home directory", p)
		}
	}

	// [alerts]
	if !reRepo.MatchString(h.Alerts.Repo) {
		add("alerts.repo", "%q must be owner/name", h.Alerts.Repo)
	}
	errs = append(errs, secretPath("alerts.token_file", h.Alerts.TokenFile, false)...)

	// [launch]
	if !reTimespan.MatchString(h.Launch.SyncInterval) {
		add("launch.sync_interval", "%q must be a systemd timespan like 10min", h.Launch.SyncInterval)
	}
	if h.Launch.KeepReleases < 2 {
		add("launch.keep_releases", "must be at least 2, so a rollback target exists")
	}
	errs = append(errs, secretPath("launch.repo_token_file", h.Launch.RepoTokenFile, true)...)
	errs = append(errs, limits("launch", h.Launch.MemoryMax, h.Launch.CPUQuota, false)...)

	// [[experiment]]
	seenExp := map[string]int{}
	seenName := map[string]int{}
	seenDomain := map[string]string{}
	for i, e := range h.Experiments {
		f := fmt.Sprintf("experiment[%d]", i)
		switch {
		case e.Name == "":
			add(f+".name", "required")
		case len(e.Name) > MaxName || !reName.MatchString(e.Name):
			add(f+".name", "%q must be lowercase letters, digits and hyphens, start with a letter, at most %d characters", e.Name, MaxName)
		case e.Name == PingName:
			add(f+".name", "%q is reserved for Caddy's own ping site (D52)", e.Name)
		case e.Name == LogsName:
			add(f+".name", "%q is reserved for the log viewer (D79)", e.Name)
		}
		if j, ok := seenName[e.Name]; ok && e.Name != "" {
			add(f+".name", "%q is already used by experiment[%d]", e.Name, j)
		} else {
			seenName[e.Name] = i
		}
		if !reGitRepo.MatchString(e.Repo) {
			add(f+".repo", "%q must look like github.com/owner/repo, without a scheme", e.Repo)
		}
		if e.Path != "" && (path.IsAbs(e.Path) || path.Clean(e.Path) != e.Path || strings.HasPrefix(e.Path, "..")) {
			add(f+".path", "%q must be a clean path relative to the repo root", e.Path)
		}
		if !reBranch.MatchString(e.Branch) || strings.Contains(e.Branch, "..") {
			add(f+".branch", "%q is not a valid branch name", e.Branch)
		}
		errs = append(errs, limits(f, e.MemoryMax, e.CPUQuota, true)...)
		for j, d := range e.Domains {
			fd := fmt.Sprintf("%s.domains[%d]", f, j)
			switch {
			case len(d) > 253 || !reDomain.MatchString(d):
				add(fd, "%q is not a valid domain (lowercase, no scheme, port, path or wildcard)", d)
			case strings.HasSuffix(d, "."+h.Caddy.Domain):
				add(fd, "%q is under caddy.domain, whose names come from the experiments' own (name = ...)", d)
			case seenDomain[d] != "":
				add(fd, "%q is already used by %s", d, seenDomain[d])
			default:
				seenDomain[d] = fd
			}
		}
		errs = append(errs, readPaths(f+".read_paths", e.ReadPaths, e.Public)...)
		// The same folder may run twice from different branches, under
		// different names (D60), but never twice from the same branch.
		key := e.Repo + "//" + e.Path + "@" + e.Branch
		if j, ok := seenExp[key]; ok {
			add(f, "same repo, path and branch as experiment[%d]", j)
		}
		seenExp[key] = i
	}

	sort.Strings(errs)
	return errs
}

func secretPath(field, p string, optional bool) []string {
	if p == "" {
		if optional {
			return nil
		}
		return []string{field + ": required"}
	}
	if !isCleanAbs(p) || !strings.HasPrefix(p, SecretsDir) || p == strings.TrimSuffix(SecretsDir, "/") {
		return []string{fmt.Sprintf("%s: %q must be a file under %s", field, p, SecretsDir)}
	}
	return nil
}

func limits(prefix, mem, cpu string, optional bool) []string {
	var errs []string
	if !(optional && mem == "") && mem != "infinity" && !reSize.MatchString(mem) {
		errs = append(errs, fmt.Sprintf("%s.memory_max: %q must be a size like 512M", prefix, mem))
	}
	if !(optional && cpu == "") && !reCPU.MatchString(cpu) {
		errs = append(errs, fmt.Sprintf("%s.cpu_quota: %q must be a percentage like 100%%", prefix, cpu))
	}
	return errs
}

// ProtectedPaths are what read_paths may never reach (D97): a path equal
// to one, inside one, or above one (which would show it) is refused.
// Unix permissions still apply inside a mount, so most of these would be
// unreadable anyway; refusing them keeps a typo or a bad idea from
// getting as far as the box.
var ProtectedPaths = []string{
	strings.TrimSuffix(SecretsDir, "/"),   // every experiment's secrets
	"/var/cache/launch",                   // clones of private repos, launch's records, other releases
	"/var/lib/launch", "/var/lib/private", // every experiment's data (DynamicUser)
	"/root", "/home", "/var/home", "/var/roothome", // homes
	"/dev", "/proc", "/sys", // the sandbox's own views of the kernel
	"/var/lib/caddy",                                   // certificates' private keys
	"/etc/ssh",                                         // the host's keys
	"/var/log/journal",                                 // every unit's logs
	"/var/lib/gantry/alerts", "/var/lib/gantry/backup", // gantry's own records
}

// PrivateOnlyPaths say what's weak or out of date on the box, so a public
// experiment may not read them (D106). status.json, in /run/gantry,
// carries the posture findings too.
var PrivateOnlyPaths = []string{"/var/lib/gantry/posture", "/run/gantry"}

// rePathChars keeps a read path a single, literal unit-file word: no
// whitespace or quotes (word splitting), % (systemd specifiers), :
// (mount options) or backslashes (escapes).
var rePathChars = regexp.MustCompile(`^[A-Za-z0-9._@+/-]+$`)

func readPaths(field string, paths []string, public bool) []string {
	var errs []string
	seen := map[string]bool{}
	for i, p := range paths {
		f := fmt.Sprintf("%s[%d]", field, i)
		switch {
		case !isCleanAbs(p) || p == "/":
			errs = append(errs, fmt.Sprintf("%s: %q must be a clean absolute path, not /", f, p))
		case !rePathChars.MatchString(p):
			errs = append(errs, fmt.Sprintf("%s: %q may use only letters, digits and . _ @ + / -", f, p))
		case seen[p]:
			errs = append(errs, fmt.Sprintf("%s: duplicate path %q", f, p))
		default:
			for _, q := range ProtectedPaths {
				if within(p, q) || within(q, p) {
					errs = append(errs, fmt.Sprintf("%s: %q would expose %s, which experiments never read", f, p, q))
					break
				}
			}
			for _, q := range PrivateOnlyPaths {
				if public && (within(p, q) || within(q, p)) {
					errs = append(errs, fmt.Sprintf("%s: %q would show %s to a public experiment; only a private one may read it", f, p, q))
					break
				}
			}
		}
		seen[p] = true
	}
	return errs
}

// within reports whether clean absolute path p is dir or inside it.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

func isCleanAbs(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p
}
