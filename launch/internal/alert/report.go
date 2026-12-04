package alert

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Secret-looking values never leave the box (D31): tokens, bcrypt hashes,
// and NAME=value lines whose name says it's a secret.
var redactions = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(github_pat_|ghp_|gho_|ghs_)[A-Za-z0-9_]+`), "[redacted]"},
	{regexp.MustCompile(`\$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{53}`), "[redacted]"},
	{regexp.MustCompile(`^(.*[A-Z_]*(HASH|TOKEN|SECRET|PASSWORD|KEY)=).*$`), "${1}[redacted]"},
}

// Redact blanks secret-looking values in one log line.
func Redact(line string) string {
	for _, r := range redactions {
		line = r.re.ReplaceAllString(line, r.with)
	}
	return line
}

// Run executes a command and returns its output; replaceable in tests.
var Run = func(name string, args ...string) string {
	out, _ := exec.Command(name, args...).Output()
	return strings.TrimRight(string(out), "\n")
}

// FailureBody describes a failed unit: result, exit status, image version
// and the last 50 journal lines, redacted and capped at 300 characters.
func FailureBody(host, unit, imageVersion string, now time.Time) string {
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
	b.WriteString("Last 50 journal lines (secret-looking values redacted):\n\n```\n")
	for _, line := range strings.Split(Run("journalctl", "-u", unit, "-n", "50", "--no-pager", "-o", "short-iso"), "\n") {
		line = Redact(line)
		if len(line) > 300 {
			line = line[:300]
		}
		b.WriteString(line + "\n")
	}
	fmt.Fprintf(&b, "```\n\nThis issue closes itself when `%s` next succeeds. More: `ssh %s journalctl -u %s`\n", unit, host, unit)
	return b.String()
}
