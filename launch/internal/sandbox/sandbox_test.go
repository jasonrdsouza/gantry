package sandbox

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestPropertiesFromRealUnits(t *testing.T) {
	tmpl, err := os.ReadFile("../../../files/usr/lib/systemd/system/launch@.service")
	if err != nil {
		t.Fatal(err)
	}
	dropIn, err := os.ReadFile("../render/testdata/runtime/run/systemd/system/launch@hello.service.d/50-launch.conf")
	if err != nil {
		t.Fatal(err)
	}
	p := Properties("hello", tmpl, dropIn)
	for _, want := range []string{
		"DynamicUser=yes", "User=launch-hello", "StateDirectory=launch/hello",
		"WorkingDirectory=/var/cache/launch/releases/hello/current",
		"ProtectSystem=strict", "SystemCallFilter=@system-service", "MemoryDenyWriteExecute=yes",
		// Of launch's cache, only its own releases; none of the box's state (D97).
		"TemporaryFileSystem=/var/cache/launch:ro",
		"BindReadOnlyPaths=/var/cache/launch/releases/hello",
		"TemporaryFileSystem=/var/lib/gantry:ro /run/gantry:ro",
		`Environment="GREETING=hello \"world\" 100%"`,
		"LoadCredential=api-key:/etc/gantry/secrets/hello/api-key",
		"MemoryMax=1G",
	} {
		if !slices.Contains(p, want) {
			t.Errorf("missing %s in\n%s", want, strings.Join(p, "\n"))
		}
	}
	for _, x := range p {
		k, _, _ := strings.Cut(x, "=")
		if skip[k] || strings.HasPrefix(k, "OnFailure") || strings.HasPrefix(k, "Description") || strings.Contains(x, "%i") {
			t.Errorf("unexpected %s", x)
		}
	}
}
