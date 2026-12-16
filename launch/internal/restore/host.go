package restore

import (
	"fmt"
	"io"
	"os/exec"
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
	return exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil
}

func (h Host) Systemctl(args ...string) error { return h.run("systemctl", args...) }

// Restorecon gives restored files their policy labels: a renamed file
// keeps the label of the place it was written.
func (h Host) Restorecon(paths ...string) error {
	return h.run("restorecon", append([]string{"-R", "-F"}, paths...)...)
}
