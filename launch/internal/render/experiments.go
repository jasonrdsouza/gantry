package render

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/manifest"
)

// Where launch's derived state and rendered files live (D46). Everything
// under CacheDir is regenerable from host.toml and git; losing it costs a
// rebuild, never a decision.
const (
	CacheDir    = "/var/cache/launch"
	ReleasesDir = CacheDir + "/releases" // <name>/<tree-hash>/, plus <name>/current
	CaddyDir    = CacheDir + "/caddy"    // <name>.caddy, imported by the Caddyfile
	// DropInRoot is runtime-only: drop-ins are rewritten on every sync and
	// at boot, so nothing is written to /etc and nothing can drift there.
	DropInRoot = "/run/systemd/system"
)

// Deployed is one experiment as launch-sync is about to run it: the host's
// entry, its manifest, and the port it was allocated.
type Deployed struct {
	Entry    hostcfg.Experiment
	Manifest *manifest.Manifest
	Port     int // 0 for static experiments
}

// Source names where the experiment comes from (hostcfg.Experiment.Source).
func (d Deployed) Source() string { return d.Entry.Source() }

// Limits returns the experiment's memory and CPU limits: its own override
// in host.toml, else the [launch] defaults.
func Limits(h *hostcfg.Host, e hostcfg.Experiment) (mem, cpu string) {
	mem, cpu = h.Launch.MemoryMax, h.Launch.CPUQuota
	if e.MemoryMax != "" {
		mem = e.MemoryMax
	}
	if e.CPUQuota != "" {
		cpu = e.CPUQuota
	}
	return mem, cpu
}

const runtimeHeader = "# Rendered by `launch render` from host.toml and the experiment's launch.toml.\n# Do not edit: rewritten on every sync. Source: %s\n"

// Experiment renders one experiment's files, at absolute paths on the box
// (written under a root by Write): its Caddy site and, unless it's
// static, its launch@<name> drop-in.
func Experiment(h *hostcfg.Host, d Deployed) []File {
	files := []File{caddySite(h, d)}
	if d.Manifest.Static == "" {
		files = append(files, dropIn(h, d))
	}
	return files
}

// BoxStatusDirs are what reads_box_status mounts into an experiment's
// sandbox: the status file's directory and the posture report's (D97).
var BoxStatusDirs = [2]string{"/run/gantry", "/var/lib/gantry/posture"}

// ReleaseDir is the directory a running experiment uses: the current
// release, a symlink launch-sync swaps on deploy and rollback.
func ReleaseDir(name string) string {
	return ReleasesDir + "/" + name + "/current"
}

func caddySite(h *hostcfg.Host, d Deployed) File {
	m := d.Manifest
	var b strings.Builder
	fmt.Fprintf(&b, runtimeHeader, d.Source())
	exposure := "private: basic auth"
	if d.Entry.Public {
		exposure = "public (host.toml)"
	}
	fmt.Fprintf(&b, "# %s\n%s.%s {\n\timport gantry_common\n", exposure, d.Entry.Name, h.Caddy.Domain)
	if !d.Entry.Public {
		b.WriteString("\timport gantry_private\n")
	}
	if m.Static != "" {
		// try_files falls back to index.html, so single-page apps can
		// route on the client.
		fmt.Fprintf(&b, "\troot * %s\n\ttry_files {path} {path}/ /index.html\n\tfile_server\n",
			path.Join(ReleaseDir(d.Entry.Name), m.Static))
	} else {
		fmt.Fprintf(&b, "\treverse_proxy 127.0.0.1:%d\n", d.Port)
	}
	b.WriteString("}\n")
	return File{Path: strings.TrimPrefix(CaddyDir, "/") + "/" + d.Entry.Name + ".caddy", Mode: 0o644, Content: b.String()}
}

func dropIn(h *hostcfg.Host, d Deployed) File {
	m := d.Manifest
	mem, cpu := Limits(h, d.Entry)
	var b strings.Builder
	fmt.Fprintf(&b, runtimeHeader, d.Source())
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=launch experiment %s (%s)\n", d.Entry.Name, d.Source())
	b.WriteString("\n[Service]\n")
	// HOST is a hint for frameworks that read it; SocketBindAllow is the
	// rule: the experiment can listen on its own port and nothing else.
	fmt.Fprintf(&b, "Environment=PORT=%d HOST=127.0.0.1\n", d.Port)
	keys := make([]string, 0, len(m.Env))
	for k := range m.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "Environment=\"%s\"\n", unitEscape(k+"="+m.Env[k], false))
	}
	for _, s := range m.Secrets {
		fmt.Fprintf(&b, "LoadCredential=%s:%s%s/%s\n", s, hostcfg.SecretsDir, d.Entry.Name, s)
	}
	fmt.Fprintf(&b, "SocketBindAllow=tcp:%d\nSocketBindDeny=any\n", d.Port)
	if d.Entry.ReadsBoxStatus {
		// The template hides the box's state; this mounts back, read-only,
		// what a status page shows (D97). Directories, not files: both
		// are replaced by rename, which a file mount wouldn't follow.
		fmt.Fprintf(&b, "BindReadOnlyPaths=%s %s\n", BoxStatusDirs[0], BoxStatusDirs[1])
	}
	fmt.Fprintf(&b, "MemoryMax=%s\nCPUQuota=%s\n", mem, cpu)
	fmt.Fprintf(&b, "ExecStart=/usr/bin/sh -c \"%s\"\n", unitEscape(m.Run, true))
	return File{
		Path:    strings.TrimPrefix(DropInRoot, "/") + "/launch@" + d.Entry.Name + ".service.d/50-launch.conf",
		Mode:    0o644,
		Content: b.String(),
	}
}

// unitEscape makes s safe inside a double-quoted systemd unit value:
// backslashes and quotes are escaped, % specifiers doubled, and, for
// command lines, $ doubled so systemd passes it to the shell untouched.
func unitEscape(s string, command bool) string {
	r := []string{`\`, `\\`, `"`, `\"`, `%`, `%%`}
	if command {
		r = append(r, `$`, `$$`)
	}
	return strings.NewReplacer(r...).Replace(s)
}
