package restore

import (
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// Host is the real System: systemctl and restorecon.
type Host struct{ Out io.Writer }

func (h Host) run(name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Stdout, c.Stderr = h.Out, h.Out
	if err := c.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (h Host) Active(unit string) bool {
	// list-units, not is-active: is-active loads the unit, and a static
	// experiment's launch@ unit has no ExecStart (D78), so loading it logs
	// "Service has no ExecStart=... Refusing" at error level. list-units
	// only reports units already loaded, and a unit that isn't loaded
	// isn't running.
	out, err := exec.Command("systemctl", "list-units", "--state=active", "--plain", "--no-legend", unit).Output()
	return err == nil && strings.HasPrefix(string(out), unit+" ")
}

func (h Host) Systemctl(args ...string) error { return h.run("systemctl", args...) }

// Restorecon gives restored files their policy labels: a renamed file
// keeps the label of the place it was written.
func (h Host) Restorecon(paths ...string) error {
	return h.run("restorecon", append([]string{"-R", "-F"}, paths...)...)
}
