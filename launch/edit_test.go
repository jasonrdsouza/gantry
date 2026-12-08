package main

import (
	"os"
	"strings"
	"testing"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

func realHost(t *testing.T) *hostcfg.Host {
	t.Helper()
	b, err := os.ReadFile("../host.toml")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hostcfg.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAddText(t *testing.T) {
	h := realHost(t)
	e := hostcfg.Experiment{Name: "status", Repo: "github.com/jasonrdsouza/gantry", Path: "experiments/status", Branch: "main"}
	title, body := addText(h, e)
	if title != "launch add status (private)" {
		t.Errorf("title %q", title)
	}
	for _, want := range []string{
		"Adds **status** to dsouza-lab: `experiments/status` in jasonrdsouza/gantry, branch `main`.",
		"https://status.lab.dsouza.io (private: behind the basic-auth login)",
		"within one sync (every " + h.Launch.SyncInterval + ")",
		"**Undo:** `launch rm status`",
		"```toml\n[[experiment]]\nname = \"status\"\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
	t.Logf("\n%s\n\n%s", title, body)
}

func TestRmText(t *testing.T) {
	h := realHost(t)
	x := hostcfg.Experiment{Name: "weather", Repo: "github.com/jasonrdsouza/moonshots", Path: "weather-viz", Branch: "beta", Public: true}
	title, body := rmText(h, x)
	if title != "launch rm weather" {
		t.Errorf("title %q", title)
	}
	for _, want := range []string{
		"Removes **weather** from dsouza-lab: `weather-viz` in jasonrdsouza/moonshots, branch `beta`.",
		"removes https://weather.lab.dsouza.io",
		"`/var/lib/launch/weather` stays on the box",
		"**Undo:** `launch add github.com/jasonrdsouza/moonshots --path weather-viz --branch beta --name weather --public`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
	// A repo-root experiment with the default name and branch: the undo
	// command is just the repo.
	_, body = rmText(h, hostcfg.Experiment{Name: "blog", Repo: "github.com/jasonrdsouza/blog", Branch: "main"})
	if !strings.Contains(body, "the root of jasonrdsouza/blog, branch `main`") || !strings.Contains(body, "**Undo:** `launch add github.com/jasonrdsouza/blog`\n") {
		t.Errorf("repo-root body:\n%s", body)
	}
	t.Logf("\n%s\n\n%s", title, body)
}
