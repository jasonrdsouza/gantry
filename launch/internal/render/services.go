package render

import (
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

// FirewallZone renders [firewall] as firewalld's default zone. firewalld
// reads its default zone name only from /etc/firewalld/firewalld.conf and
// falls back to "public", so the zone ships as public.xml in /usr (D26):
// no edit to a shared /etc file, and `firewall-cmd --list-all` shows it.
func FirewallZone(h *hostcfg.Host) File {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n")
	b.WriteString("<!-- Rendered from host.toml [firewall] at image build by `launch render-image`.\n     Do not edit: change host.toml in git. -->\n")
	b.WriteString("<zone target=\"DROP\">\n")
	b.WriteString("  <short>gantry</short>\n")
	b.WriteString("  <description>gantry: public_ports from anywhere, ssh only from ssh_from, everything else dropped.</description>\n")
	for _, p := range h.Firewall.PublicPorts {
		fmt.Fprintf(&b, "  <port protocol=\"tcp\" port=\"%d\"/>\n", p)
	}
	for _, s := range h.Firewall.SSHFrom {
		family := "ipv4"
		if p, err := netip.ParsePrefix(s); err == nil && p.Addr().Is6() {
			family = "ipv6"
		}
		fmt.Fprintf(&b, "  <rule family=%q>\n    <source address=%q/>\n    <service name=\"ssh\"/>\n    <accept/>\n  </rule>\n", family, s)
	}
	b.WriteString("</zone>\n")
	return File{Path: "usr/lib/firewalld/zones/public.xml", Mode: 0o644, Content: b.String()}
}

// Caddyfile renders the host's Caddy config: global options, the shared
// snippets, the ping site (D52), and an import of the per-experiment sites
// `launch render` writes on the box (D46).
// GatewaySocket is where systemd-journal-gatewayd listens for the log
// viewer: set by the image's drop-in for its socket unit (D79).
const GatewaySocket = "/run/gantry/journal-gateway.sock"

func Caddyfile(h *hostcfg.Host) File {
	c := `# Rendered from host.toml [caddy] at image build by ` + "`launch render-image`" + `.
# Do not edit: change host.toml in git. Check with: caddy validate --config <this file>
{
	# No admin API: on TCP loopback any local process (every experiment)
	# could reconfigure Caddy, and SELinux denies it anyway (httpd_t may only
	# bind web ports). Config changes restart Caddy instead (D31).
	admin off

	# TCP only: the firewall and the cloud firewall open tcp/443, not udp,
	# so don't advertise HTTP/3.
	servers {
		protocols h1 h2
	}
}

# Every site: HSTS keeps browsers on HTTPS after the first visit, standard
# security headers, and access logs to stderr, which is the journal.
(gantry_common) {
	header {
		Strict-Transport-Security "max-age=31536000"
		X-Content-Type-Options "nosniff"
		Referrer-Policy "strict-origin-when-cross-origin"
		X-Frame-Options "SAMEORIGIN"
		-Server
	}
	log

	# Errors Caddy itself raises (an experiment down: 502/503/504; a
	# cancelled private sign-in: 401) get the gantry error page (D72).
	# Errors an experiment returns itself pass through untouched.
	handle_errors {
		header Cache-Control "no-store"
		root * /usr/share/gantry/www
		rewrite * /error.html
		templates
		file_server {
			status {err.status_code}
		}
	}
}

# Private sites: one shared credential. The bcrypt hash comes from
# ` + h.Caddy.PrivateHashFile + ` (EnvironmentFile=), never from git.
(gantry_private) {
	basic_auth {
		` + h.Caddy.PrivateUser + ` {$PRIVATE_AUTH_HASH}
	}
}

# Caddy's own liveness check, public and independent of launch (D52):
# it shows certificates, the redirect and the headers working even when
# no experiment is running.
` + hostcfg.PingName + `.` + h.Caddy.Domain + ` {
	import gantry_common
	respond "pong" 200
}

# The log viewer (D79), private. The page is static files from the image;
# the journal comes from systemd-journal-gatewayd on a Unix socket only
# Caddy can open (root:caddy 0660), and only its read-only queries are
# passed through: entries, boots and a field's values. Responses are
# compressed (a JSON entry carries every field, about 1 KB), and flushed
# as they come so a followed log streams.
#
# Anyone can put text in the journal (a request's path, a username), so
# the policy lets the page run and reach only its own files (D107). It's
# set on what these handlers answer (the >), not on the error page,
# whose styles are inline. no-cache: a page and its script must match.
` + hostcfg.LogsName + `.` + h.Caddy.Domain + ` {
	import gantry_common
	import gantry_private
	@journal {
		method GET
		path /entries /boots /fields/*
	}
	handle @journal {
		header >Content-Security-Policy "default-src 'none'; frame-ancestors 'none'"
		encode zstd gzip
		reverse_proxy unix/` + GatewaySocket + ` {
			flush_interval -1
		}
	}
	handle {
		header {
			>Content-Security-Policy "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
			>Cache-Control "no-cache"
		}
		root * /usr/share/gantry/logs
		file_server
	}
}

# Experiments: one site each, rendered on the box by ` + "`launch render`" + `
# from host.toml and each launch.toml (D46). A glob matching nothing is
# fine, so Caddy starts before the first sync and with no experiments.
import ` + CaddyDir + `/*.caddy
`
	return File{Path: "usr/share/gantry/Caddyfile", Mode: 0o644, Content: c}
}

// Journald renders [logs]. Persistent storage keeps logs across update
// reboots.
func Journald(h *hostcfg.Host) File {
	return File{Path: "usr/lib/systemd/journald.conf.d/gantry.conf", Mode: 0o644, Content: header +
		"[Journal]\nStorage=persistent\n" +
		"SystemMaxUse=" + h.Logs.MaxUse + "\n" +
		"MaxRetentionSec=" + h.Logs.MaxRetention + "\n"}
}

// RebootWindow renders [updates] reboot_window, or nothing when it's empty
// (stock bootc timer). The stock service fetches, stages and reboots in
// one step, so the timer moves into the window: it fires at the window's
// start with a random delay that leaves 10 minutes before the end (D10).
func RebootWindow(h *hostcfg.Host) (File, bool) {
	w := h.Updates.RebootWindow
	if w == "" {
		return File{}, false
	}
	start, end, _ := strings.Cut(w, "-")
	s, _ := time.Parse("15:04", start)
	e, _ := time.Parse("15:04", end)
	length := e.Sub(s)
	if length <= 0 {
		length += 24 * time.Hour // window crosses midnight
	}
	delay := max(length-10*time.Minute, 0)
	return File{Path: "usr/lib/systemd/system/bootc-fetch-apply-updates.timer.d/gantry-reboot-window.conf", Mode: 0o644, Content: header +
		"# reboot_window = \"" + w + "\" (" + h.Timezone + ")\n" +
		"[Timer]\n" +
		"OnBootSec=\n" +
		"OnUnitInactiveSec=\n" +
		"OnCalendar=*-*-* " + start + ":00\n" +
		fmt.Sprintf("RandomizedDelaySec=%dmin\n", int(delay.Minutes())) +
		"Persistent=false\n"}, true
}

// SyncTimer renders [launch] sync_interval as a drop-in for the image's
// launch-sync.timer: how long after one sync finishes the next starts. It
// adds to the timer and never assigns an empty value: in systemd, that
// resets every timer setting, including the unit's OnActiveSec, which
// left the timer unable to ever fire (found on the box).
func SyncTimer(h *hostcfg.Host) File {
	return File{Path: "usr/lib/systemd/system/launch-sync.timer.d/gantry-interval.conf", Mode: 0o644, Content: header +
		"# [launch] sync_interval\n[Timer]\nOnUnitInactiveSec=" + h.Launch.SyncInterval + "\n"}
}

// BackupTimer renders [backup] schedule as a drop-in for the image's
// gantry-backup.timer: the local time the nightly backup starts.
func BackupTimer(h *hostcfg.Host) File {
	return File{Path: "usr/lib/systemd/system/gantry-backup.timer.d/gantry-schedule.conf", Mode: 0o644, Content: header +
		"# [backup] schedule (" + h.Timezone + ")\n[Timer]\nOnCalendar=*-*-* " + h.Backup.Schedule + ":00\n"}
}

// DriftTimer renders [drift] schedule as a drop-in for the image's
// gantry-drift-check.timer.
func DriftTimer(h *hostcfg.Host) File {
	return File{Path: "usr/lib/systemd/system/gantry-drift-check.timer.d/gantry-schedule.conf", Mode: 0o644, Content: header +
		"# [drift] schedule (" + h.Timezone + ")\n[Timer]\nOnCalendar=" + h.Drift.Schedule + "\n"}
}

// DriftConf renders what the host checks (/usr/libexec/gantry/checks.sh)
// need from host.toml as plain "key value" lines, so the shell never
// parses TOML: the admin, the image the box must run, and [drift]'s
// allowlists, one pattern a line.
func DriftConf(h *hostcfg.Host) File {
	var b strings.Builder
	b.WriteString(header + "# Read by /usr/libexec/gantry/checks.sh (drift-check, verify-host).\n")
	fmt.Fprintf(&b, "admin %s\nimage %s\n", h.Admin.User, h.Updates.Image)
	for _, l := range []struct {
		key  string
		vals []string
	}{{"etc_allow", h.Drift.EtcAllow}, {"var_allow", h.Drift.VarAllow}, {"home_allow", h.Drift.HomeAllow}} {
		for _, v := range l.vals {
			fmt.Fprintf(&b, "%s %s\n", l.key, v)
		}
	}
	return File{Path: "usr/share/gantry/drift.conf", Mode: 0o644, Content: b.String()}
}
