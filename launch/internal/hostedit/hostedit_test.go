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
	out, err := Add(src, hostcfg.Experiment{Repo: "github.com/jasonrdsouza/gantry", Path: "experiments/hostedit-test"})
	if err != nil {
		t.Fatal(err)
	}
	want := "\n\n[[experiment]]\nrepo = \"github.com/jasonrdsouza/gantry\"\npath = \"experiments/hostedit-test\"\nbranch = \"main\"\npublic = false\n"
	if !strings.HasSuffix(string(out), want) {
		t.Errorf("added entry:\n%s", out[len(src)-20:])
	}
	if _, err := Add(out, hostcfg.Experiment{Repo: "github.com/jasonrdsouza/gantry", Path: "experiments/hostedit-test"}); err == nil {
		t.Error("adding a duplicate succeeded")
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
repo = "github.com/jasonrdsouza/moonshots"
path = "zz-a"

# b: the weather one
[[experiment]]
repo = "github.com/jasonrdsouza/moonshots"
path = "zz-b"
public = true
# a trailing note about c

[[experiment]]
repo = "github.com/jasonrdsouza/zz-c"
`
	out, _, err := Remove([]byte(src), "zz-b")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, gone := range []string{`path = "zz-b"`, "the weather one", "public = true"} {
		if strings.Contains(s, gone) {
			t.Errorf("%q still there:\n%s", gone, s)
		}
	}
	for _, kept := range []string{`path = "zz-a"`, "a trailing note about c", `repo = "github.com/jasonrdsouza/zz-c"`, "[launch]"} {
		if !strings.Contains(s, kept) {
			t.Errorf("%q removed:\n%s", kept, s)
		}
	}
	if strings.Contains(s, "\n\n\n") {
		t.Errorf("left a double blank line:\n%s", s)
	}
	// Repo-root experiments go by the repo's name.
	if _, x, err := Remove(out, "zz-c"); err != nil || x.Repo != "github.com/jasonrdsouza/zz-c" {
		t.Errorf("remove by repo name: %+v %v", x, err)
	}
}

func TestRemoveErrors(t *testing.T) {
	src := string(base(t)) + `
[[experiment]]
repo = "github.com/jasonrdsouza/moonshots"
path = "zz/x/app"

[[experiment]]
repo = "github.com/jasonrdsouza/moonshots"
path = "zz/y/app"
`
	if _, _, err := Remove([]byte(src), "nope"); err == nil || !strings.Contains(err.Error(), "moonshots//zz/x/app@main") {
		t.Errorf("not found: %v", err)
	}
	if _, _, err := Remove([]byte(src), "app"); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Errorf("ambiguous: %v", err)
	}
	if _, _, err := Remove([]byte(src), "zz/y/app"); err != nil {
		t.Errorf("by full path: %v", err)
	}
}
