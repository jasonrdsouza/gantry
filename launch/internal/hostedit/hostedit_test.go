package hostedit

import (
	"os"
	"strings"
	"testing"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

func base(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../../host.toml") // the real one, comments and all
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAddThenRemoveRoundTrips(t *testing.T) {
	src := base(t)
	e := hostcfg.Experiment{Repo: "github.com/jasonrdsouza/gantry", Path: "experiments/hostedit-test"}
	e.Name = DefaultName(e)
	out, err := Add(src, e)
	if err != nil {
		t.Fatal(err)
	}
	want := "\n\n[[experiment]]\nname = \"hostedit-test\"\nrepo = \"github.com/jasonrdsouza/gantry\"\npath = \"experiments/hostedit-test\"\nbranch = \"main\"\npublic = false\n"
	if !strings.HasSuffix(string(out), want) {
		t.Errorf("added entry:\n%s", out[len(src)-20:])
	}
	if _, err := Add(out, e); err == nil {
		t.Error("adding a duplicate succeeded")
	}
	// The same folder from another branch needs its own name (D60).
	beta := e
	beta.Branch = "beta"
	if _, err := Add(out, beta); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("same name twice: %v", err)
	}
	beta.Name = "hostedit-test-beta"
	if _, err := Add(out, beta); err != nil {
		t.Errorf("same folder, other branch, own name: %v", err)
	}
	back, removed, err := Remove(out, "hostedit-test")
	if err != nil {
		t.Fatal(err)
	}
	if removed.Path != "experiments/hostedit-test" {
		t.Errorf("removed %+v", removed)
	}
	if strings.TrimRight(string(back), "\n") != strings.TrimRight(string(src), "\n") {
		t.Errorf("round trip changed host.toml:\n%s", back)
	}
}

func TestRemoveMiddleKeepsNeighbours(t *testing.T) {
	src := string(base(t)) + `
[[experiment]]
name = "zz-a"
repo = "github.com/jasonrdsouza/moonshots"
path = "zz-a"

# b: the weather one
[[experiment]]
name = "zz-b"
repo = "github.com/jasonrdsouza/moonshots"
path = "zz-b"
public = true
# a trailing note about c

[[experiment]]
name = "zz-c"
repo = "github.com/jasonrdsouza/zz-c"
`
	out, _, err := Remove([]byte(src), "zz-b")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, gone := range []string{`path = "zz-b"`, "the weather one"} {
		if strings.Contains(s, gone) {
			t.Errorf("%q still there:\n%s", gone, s)
		}
	}
	// zz-b's "public = true" went with it; the real host.toml's own public
	// entries (the base) stay.
	if n, want := strings.Count(s, "public = true"), strings.Count(string(base(t)), "public = true"); n != want {
		t.Errorf(`"public = true" appears %d times, want %d (the base's):\n%s`, n, want, s)
	}
	for _, kept := range []string{`path = "zz-a"`, "a trailing note about c", `repo = "github.com/jasonrdsouza/zz-c"`, "[launch]"} {
		if !strings.Contains(s, kept) {
			t.Errorf("%q removed:\n%s", kept, s)
		}
	}
	if strings.Contains(s, "\n\n\n") {
		t.Errorf("left a double blank line:\n%s", s)
	}
	if _, x, err := Remove(out, "zz-c"); err != nil || x.Repo != "github.com/jasonrdsouza/zz-c" {
		t.Errorf("remove zz-c: %+v %v", x, err)
	}
}

// Remove goes by name only: never by folder, so a name that differs from
// its folder can't be confused with another entry (D60).
func TestRemoveByNameOnly(t *testing.T) {
	src := string(base(t)) + `
[[experiment]]
name = "weather"
repo = "github.com/jasonrdsouza/moonshots"
path = "zz/weather-viz"
`
	if _, _, err := Remove([]byte(src), "weather-viz"); err == nil || !strings.Contains(err.Error(), "weather (github.com/jasonrdsouza/moonshots/zz/weather-viz@main)") {
		t.Errorf("by folder: %v", err)
	}
	if _, _, err := Remove([]byte(src), "zz/weather-viz"); err == nil {
		t.Error("removed by full path")
	}
	if _, x, err := Remove([]byte(src), "weather"); err != nil || x.Path != "zz/weather-viz" {
		t.Errorf("by name: %+v %v", x, err)
	}
}

func TestDefaultName(t *testing.T) {
	for _, c := range []struct {
		e    hostcfg.Experiment
		want string
	}{
		{hostcfg.Experiment{Repo: "github.com/jasonrdsouza/gantry", Path: "experiments/status"}, "status"},
		{hostcfg.Experiment{Repo: "github.com/jasonrdsouza/blog"}, "blog"},
	} {
		e, want := c.e, c.want
		if got := DefaultName(e); got != want {
			t.Errorf("DefaultName(%+v) = %q, want %q", e, got, want)
		}
	}
}
