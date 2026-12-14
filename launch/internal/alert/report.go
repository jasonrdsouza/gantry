package alert

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

// Run executes a command and returns its output; replaceable in tests.
var Run = func(name string, args ...string) string {
	out, _ := exec.Command(name, args...).Output()
	return strings.TrimRight(string(out), "\n")
}

// FailureBody describes a failed unit for its GitHub issue: result, exit
// status, image version, and a link into the log viewer at the unit's last
// line (D80). The repo, and so the issue, is public, so the log lines
// themselves stay on the box, behind the private sites' password. logs is
// the viewer's base URL, https://logs.<domain>.
func FailureBody(host, logs, unit, imageVersion string, now time.Time) string {
	show := func(p string) string {
		if v := Run("systemctl", "show", "-p", p, "--value", unit); v != "" {
			return v
		}
		return "?"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**`%s`** failed on **%s** at %s.\n\n", unit, host, now.Format("2006-01-02 15:04 MST"))
	fmt.Fprintf(&b, "- result: `%s`, exit status: `%s` (code %s)\n", show("Result"), show("ExecMainStatus"), show("ExecMainCode"))
	fmt.Fprintf(&b, "- image: `%s`\n\n", imageVersion)
	fmt.Fprintf(&b, "**[Its logs, at the failure](%s)** (the log viewer; private).\n\n", LogsLink(logs, unit))
	fmt.Fprintf(&b, "This issue closes itself when `%s` next succeeds. On the box: `journalctl -u %s`\n", unit, unit)
	return b.String()
}

// LogsLink opens the log viewer on unit at its last line, the one the
// viewer marks with 40 entries either side: the unit's own output
// (_SYSTEMD_UNIT), not systemd's lines about it, which the viewer's unit
// filter doesn't show. With no output from the unit, the link shows its
// last day instead.
func LogsLink(logs, unit string) string {
	q := url.Values{"unit": {unit}}
	var e struct {
		Cursor string `json:"__CURSOR"`
	}
	out := Run("journalctl", "_SYSTEMD_UNIT="+unit, "-n", "1", "-o", "json", "--no-pager")
	if json.Unmarshal([]byte(out), &e) == nil && e.Cursor != "" {
		q.Set("at", e.Cursor)
	} else {
		q.Set("when", "24h")
	}
	return logs + "/?" + q.Encode()
}
