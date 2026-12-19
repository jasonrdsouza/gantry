// Command gantry-alert is /usr/libexec/gantry/alert: GitHub issues for unit
// failures, closed on recovery. Run by gantry-alert@.service, gantry-recover@.service and
// gantry-alert-flush.service; also used by the heartbeat.
//
//	alert fail <unit>                      open or update the unit's issue
//	alert recover <unit>                   close it, if one is open
//	alert open <key> <title> <body-file>   a non-unit alert (e.g. token expiry)
//	alert resolve <key> <title> <comment>  close it
//	alert flush                            send queued alerts, oldest first
package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/alert"
	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

const (
	hostConfig = "/usr/share/gantry/host.toml"
	stateDir   = "/var/lib/gantry/alerts"
	api        = "https://api.github.com"
)

const usage = `usage: alert fail <unit> | recover <unit> | open <key> <title> <body-file> | resolve <key> <title> <comment> | flush
       alert body <unit>   (print what fail would post, and send nothing)`

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		fatal(usage)
	}
	h := loadHost()
	logs := "https://" + hostcfg.LogsName + "." + h.Caddy.Domain
	if args[0] == "body" && len(args) == 2 {
		fmt.Print(alert.FailureBody(h.Hostname, logs, args[1], imageVersion(), time.Now()))
		return
	}
	// The token comes from systemd's LoadCredential=, never the environment.
	token, err := os.ReadFile(filepath.Join(os.Getenv("CREDENTIALS_DIRECTORY"), "alert-token"))
	if err != nil {
		fatal("alert token unavailable (LoadCredential=alert-token): %v", err)
	}
	a := alert.New(api, h.Alerts.Repo, strings.TrimSpace(string(token)), h.Hostname, stateDir)

	switch {
	case args[0] == "fail" && len(args) == 2:
		body := alert.FailureBody(h.Hostname, logs, args[1], imageVersion(), time.Now())
		err = a.Open(args[1], a.UnitTitle(args[1]), body)
	case args[0] == "recover" && len(args) == 2:
		err = a.Resolve(args[1], a.UnitTitle(args[1]),
			fmt.Sprintf("Recovered: `%s` succeeded on %s at %s.", args[1], h.Hostname, time.Now().Format("2006-01-02 15:04 MST")))
	case args[0] == "open" && len(args) == 4:
		var body []byte
		if body, err = os.ReadFile(args[3]); err == nil {
			err = a.Open(args[1], args[2], string(body))
		}
	case args[0] == "resolve" && len(args) == 4:
		err = a.Resolve(args[1], args[2], args[3])
	case args[0] == "flush" && len(args) == 1:
		err = a.Flush()
	default:
		fatal(usage)
	}
	if err != nil {
		fatal("%v", err)
	}
}

func loadHost() *hostcfg.Host {
	data, err := os.ReadFile(hostConfig)
	if err != nil {
		fatal("%v", err)
	}
	h, err := hostcfg.Parse(data)
	if err != nil {
		fatal("%s is invalid:\n%v", hostConfig, err)
	}
	return h
}

func imageVersion() string {
	f, err := os.Open("/usr/lib/os-release")
	if err != nil {
		return "unknown"
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if v, ok := strings.CutPrefix(s.Text(), "IMAGE_VERSION="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return "unknown"
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "alert: "+format+"\n", args...)
	os.Exit(1)
}
