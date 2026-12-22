package syncer

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/status"
)

// System is everything launch-sync does to the host besides files and
// git: systemd, SELinux labels, alerts and health checks. The real one
// runs the standard commands; tests use a fake.
type System interface {
	// Build runs an experiment's build command in a transient, sandboxed
	// unit (launch-build-<name>.service) and waits for it.
	Build(b BuildSpec) error
	Systemctl(args ...string) error
	Active(unit string) bool
	// Unit is what systemd reports about a unit: its ActiveState (active,
	// failed, inactive, ...), memory, restarts and when it started.
	Unit(unit string) status.UnitInfo
	// Disk is the size and use of the filesystem holding path.
	Disk(path string) (total, used uint64, ok bool)
	// Bootc is the booted image's build time, and any staged or rollback
	// image (bootc status).
	Bootc() (status.Bootc, bool)
	// ActiveSince is when the unit last became active (zero if unknown).
	ActiveSince(unit string) time.Time
	// LastRun is a oneshot service's last run in this boot; ok is false
	// if it hasn't run since boot.
	LastRun(unit string) (r status.Run, ok bool)
	Restorecon(path string) error
	// Alert runs /usr/libexec/gantry/alert with these arguments.
	Alert(args ...string) error
	Healthy(port int, path string, timeout time.Duration) bool
	PortBusy(port int) bool
}

// BuildSpec describes one build.
type BuildSpec struct {
	Name      string // experiment name: unit launch-build-<name>, user launch-<name>
	Staging   string // the exported tree, root-owned and world-readable
	Dir       string // the build's own directory: src/ (a copy of Staging), plus caches
	Cmd       string // launch.toml build, run with /usr/bin/sh -c in Dir/src
	MemoryMax string
	CPUQuota  string
}

// Build limits are fixed rather than per experiment: compilers need more
// memory than most experiments do at runtime (D50).
const (
	BuildMemoryMax = "2G"
	BuildCPUQuota  = "200%"
	BuildTimeout   = "20min"
)

// BuildScript runs in the build's directory: copy the staged tree to a
// fresh src/, then run the build command there. $1 is the staging
// directory, $2 the command.
const BuildScript = `set -e; rm -rf src; mkdir -p home; cp -R "$1" src; cd src; exec sh -c "$2"`

// Host is the real System.
type Host struct{ AlertBin string }

func (Host) Build(b BuildSpec) error {
	c := exec.Command("systemd-run", buildArgs(b)...)
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("build failed (%v): see journalctl -u launch-build-%s %s", err, b.Name, strings.TrimSpace(string(out)))
	}
	return nil
}

// buildArgs is the build's transient unit. Its sandbox is the experiment's
// own (launch@.service) wherever that makes sense for a build; a test
// fails if the unit gains a restriction this lacks (D105).
func buildArgs(b BuildSpec) []string {
	unit := "launch-build-" + b.Name
	// CacheDirectory is the build's only writable path. With DynamicUser
	// it lives at /var/cache/private/launch-build/<name> (b.Dir). The
	// build copies the staged tree into it itself, so every file belongs
	// to the build user from the start; root never writes there (D50).
	cache := "/var/cache/launch-build/" + b.Name
	return []string{
		"--wait", "--collect", "--quiet", "--unit=" + unit,
		"--description=launch build " + b.Name,
		"-p", "DynamicUser=yes", "-p", "User=launch-" + b.Name,
		"-p", "CacheDirectory=launch-build/" + b.Name,
		"-p", "WorkingDirectory=" + cache,
		"-p", "UMask=0022",
		"-p", "ProtectSystem=strict", "-p", "ProtectHome=yes", "-p", "PrivateTmp=yes",
		"-p", "PrivateDevices=yes", "-p", "NoNewPrivileges=yes",
		"-p", "CapabilityBoundingSet=", "-p", "RestrictSUIDSGID=yes",
		"-p", "ProtectKernelTunables=yes", "-p", "ProtectKernelModules=yes",
		"-p", "ProtectKernelLogs=yes", "-p", "ProtectControlGroups=yes",
		"-p", "ProtectClock=yes", "-p", "ProtectHostname=yes",
		"-p", "RestrictNamespaces=yes", "-p", "LockPersonality=yes",
		"-p", "ProtectProc=invisible", "-p", "ProcSubset=pid",
		"-p", "RestrictRealtime=yes", "-p", "RemoveIPC=yes",
		"-p", "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX",
		"-p", "SystemCallArchitectures=native", "-p", "SystemCallFilter=@system-service",
		"-p", "SystemCallErrorNumber=EPERM", "-p", "MemoryDenyWriteExecute=yes",
		// A build has no reason to listen on a port.
		"-p", "SocketBindDeny=any",
		// Like the experiment's own unit (D97): of launch's cache only its
		// staged tree, and none of the box's state.
		"-p", "TemporaryFileSystem=/var/cache/launch:ro",
		"-p", "BindReadOnlyPaths=" + b.Staging,
		"-p", "TemporaryFileSystem=/var/lib/gantry:ro /run/gantry:ro",
		"-p", "MemoryMax=" + b.MemoryMax, "-p", "CPUQuota=" + b.CPUQuota,
		"-p", "RuntimeMaxSec=" + BuildTimeout,
		// A failed build opens its own issue; the next good build closes it.
		"-p", "OnFailure=gantry-alert@" + unit + ".service.service",
		"-p", "OnSuccess=gantry-recover@" + unit + ".service.service",
		"-E", "HOME=" + cache + "/home",
		"-E", "GOTOOLCHAIN=local",
		"-E", "GOFLAGS=-modcacherw",
		"-E", "GOPATH=" + cache + "/go",
		"-E", "GOCACHE=" + cache + "/go-build",
		"/usr/bin/sh", "-c", BuildScript, "launch-build", b.Staging, b.Cmd,
	}
}

func (Host) Systemctl(args ...string) error {
	out, err := exec.Command("systemctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (Host) Active(unit string) bool {
	return exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil
}

func (Host) Unit(unit string) status.UnitInfo {
	out, err := exec.Command("systemctl", "show", "--timestamp=unix",
		"-p", "ActiveState,MemoryCurrent,MemoryMax,NRestarts,ActiveEnterTimestamp", unit).Output()
	if err != nil {
		return status.UnitInfo{State: "unknown"}
	}
	return parseUnit(string(out))
}

// parseUnit reads `systemctl show` key=value output. systemd prints
// [not set] or infinity for figures it doesn't have; those stay zero.
func parseUnit(out string) status.UnitInfo {
	var u status.UnitInfo
	for _, l := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(l, "=")
		n, numErr := strconv.ParseUint(v, 10, 64)
		switch k {
		case "ActiveState":
			u.State = v
		case "MemoryCurrent":
			if numErr == nil {
				u.Memory = n
			}
		case "MemoryMax":
			if numErr == nil {
				u.MemoryMax = n
			}
		case "NRestarts":
			u.Restarts = int(n)
		case "ActiveEnterTimestamp":
			if sec, err := strconv.ParseInt(strings.TrimPrefix(v, "@"), 10, 64); err == nil && sec > 0 {
				u.Since = time.Unix(sec, 0)
			}
		}
	}
	return u
}

func (Host) Disk(path string) (total, used uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	bs := uint64(st.Bsize)
	return st.Blocks * bs, (st.Blocks - st.Bfree) * bs, true
}

func (Host) Bootc() (status.Bootc, bool) {
	out, err := exec.Command("bootc", "status", "--format=json").Output()
	if err != nil {
		return status.Bootc{}, false
	}
	return parseBootc(out)
}

func parseBootc(out []byte) (status.Bootc, bool) {
	type entry struct {
		Image *struct {
			Version   string    `json:"version"`
			Timestamp time.Time `json:"timestamp"`
		} `json:"image"`
	}
	var doc struct {
		Status struct {
			Booted, Staged, Rollback *entry
		} `json:"status"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return status.Bootc{}, false
	}
	var b status.Bootc
	if e := doc.Status.Booted; e != nil && e.Image != nil {
		b.Built = e.Image.Timestamp
	}
	if e := doc.Status.Staged; e != nil && e.Image != nil {
		b.Staged = e.Image.Version
	}
	if e := doc.Status.Rollback; e != nil && e.Image != nil {
		b.Rollback = e.Image.Version
	}
	return b, true
}

func (Host) ActiveSince(unit string) time.Time {
	out, err := exec.Command("systemctl", "show", "-p", "ActiveEnterTimestamp", "--timestamp=unix", "--value", unit).Output()
	if err != nil {
		return time.Time{}
	}
	sec, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(string(out)), "@"), 10, 64)
	if err != nil || sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

func (Host) LastRun(unit string) (status.Run, bool) {
	out, err := exec.Command("systemctl", "show", "--timestamp=unix",
		"-p", "ActiveState,Result,InactiveExitTimestamp,StateChangeTimestamp", unit).Output()
	if err != nil {
		return status.Run{}, false
	}
	return parseRun(string(out))
}

// parseRun reads a oneshot service's last run from `systemctl show`: it
// started when it left inactive (InactiveExitTimestamp) and, once it's
// inactive or failed again, ended at its last state change.
func parseRun(out string) (status.Run, bool) {
	kv := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			kv[k] = v
		}
	}
	unix := func(v string) time.Time {
		sec, err := strconv.ParseInt(strings.TrimPrefix(v, "@"), 10, 64)
		if err != nil || sec == 0 {
			return time.Time{}
		}
		return time.Unix(sec, 0)
	}
	r := status.Run{Start: unix(kv["InactiveExitTimestamp"]), Result: kv["Result"]}
	if r.Start.IsZero() {
		return status.Run{}, false
	}
	if st := kv["ActiveState"]; st == "inactive" || st == "failed" {
		r.End = unix(kv["StateChangeTimestamp"])
	}
	return r, true
}

func (Host) Restorecon(path string) error {
	out, err := exec.Command("restorecon", "-R", path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("restorecon %s: %v: %s", path, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (h Host) Alert(args ...string) error {
	out, err := exec.Command(h.AlertBin, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("alert %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Healthy polls an experiment's health path until it answers 2xx. A
// redirect is an answer that isn't 2xx: following it would let an
// experiment send root's request to any address, past the loopback rule
// that keeps experiments apart (D102).
func (Host) Healthy(port int, path string, timeout time.Duration) bool {
	client := http.Client{
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	url := fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
	for deadline := time.Now().Add(timeout); ; {
		if resp, err := client.Get(url); err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return true
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (Host) PortBusy(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return true
	}
	l.Close()
	return false
}
