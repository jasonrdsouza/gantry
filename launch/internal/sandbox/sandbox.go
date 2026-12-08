// Package sandbox turns an experiment's unit (the launch@.service template
// plus its rendered drop-in) into systemd-run properties, so `launch shell`
// runs a shell in exactly the sandbox the experiment runs in (D33). The
// unit files are the one source of truth; nothing here lists sandbox
// settings itself.
package sandbox

import (
	"bufio"
	"bytes"
	"strings"
)

// skip lists [Service] keys about running the experiment rather than its
// sandbox; a shell has its own command and lifetime.
var skip = map[string]bool{
	"Type": true, "Restart": true, "RestartSec": true, "RemainAfterExit": true,
	"ExecStart": true, "ExecStartPre": true, "ExecStartPost": true,
	"ExecStop": true, "ExecStopPost": true, "ExecReload": true,
	"TimeoutStartSec": true, "TimeoutStopSec": true, "RuntimeMaxSec": true,
}

// Properties returns Key=Value for every [Service] setting in the given
// unit files, in order, with the template's specifiers resolved for name.
func Properties(name string, units ...[]byte) []string {
	unit := "launch@" + name + ".service"
	var out []string
	for _, u := range units {
		section := ""
		sc := bufio.NewScanner(bytes.NewReader(u))
		for sc.Scan() {
			l := strings.TrimSpace(sc.Text())
			switch {
			case l == "" || l[0] == '#' || l[0] == ';':
				continue
			case l[0] == '[':
				section = l
				continue
			case section != "[Service]":
				continue
			}
			k, v, ok := strings.Cut(l, "=")
			if !ok || skip[strings.TrimSpace(k)] {
				continue
			}
			// systemd-run doesn't expand specifiers; resolve the ones the
			// template uses, and unescape %%.
			v = strings.NewReplacer("%i", name, "%n", unit, "%%", "%").Replace(v)
			out = append(out, strings.TrimSpace(k)+"="+v)
		}
	}
	return out
}
