package main

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/restore"
)

func TestPickArchive(t *testing.T) {
	ls := []string{
		"gs://b/gantry-20261215-083500.tar.gz.age",
		"gs://b/gantry-20261216-083400.tar.gz.age",
		"gs://b/gantry-20261209-083000.tar.gz.age",
		"gs://b/logs/",
	}
	for want, exp := range map[string]string{
		"":                                  "gs://b/gantry-20261216-083400.tar.gz.age",
		"gantry-20261215-083500.tar.gz.age": "gs://b/gantry-20261215-083500.tar.gz.age",
		"gs://b/gantry-20261209-083000.tar.gz.age": "gs://b/gantry-20261209-083000.tar.gz.age",
	} {
		if got, err := pickArchive(ls, want); err != nil || got != exp {
			t.Errorf("pickArchive(%q) = %q, %v; want %q", want, got, err, exp)
		}
	}
	if _, err := pickArchive(ls, "gantry-1999.tar.gz.age"); err == nil || !strings.Contains(err.Error(), "newest is gantry-20261216-083400") {
		t.Errorf("unknown name: %v", err)
	}
	if _, err := pickArchive([]string{"gs://b/logs/"}, ""); err == nil {
		t.Error("empty bucket accepted")
	}
}

func TestArchiveAge(t *testing.T) {
	now := time.Date(2026, 12, 16, 13, 34, 0, 0, time.UTC)
	if got := archiveAge("gs://b/gantry-20261216-083400.tar.gz.age", now); got != " (taken 5h0m0s ago)" {
		t.Errorf("got %q", got)
	}
	if got := archiveAge("gs://b/odd.tar.gz.age", now); got != "" {
		t.Errorf("got %q", got)
	}
}

// A stage that dies early must end the pipeline, not leave the stages
// before it blocked on a full pipe.
func TestPipelineEndsWhenAStageDies(t *testing.T) {
	done := make(chan error, 1)
	go func() {
		done <- pipeline(exec.Command("yes"), exec.Command("sh", "-c", "head -c 10 >/dev/null; exit 3"))
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "sh: exit status 3") {
			t.Errorf("got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("pipeline hung")
	}
}

func TestRestorePlan(t *testing.T) {
	fresh := restorePlan("gantry-x (taken 5h ago)", "jason@1.2.3.4", restore.Report{Hostname: "dsouza-lab", Image: "20261216.abc"}, false)
	for _, s := range []string{"dsouza-lab at jason@1.2.3.4, gantry 20261216.abc", "none on the box yet: all placed", "data:     none on the box yet"} {
		if !strings.Contains(fresh, s) {
			t.Errorf("fresh plan lacks %q:\n%s", s, fresh)
		}
	}
	used := restorePlan("a", "b", restore.Report{Hostname: "h", Secrets: 3, Data: []string{"notes", "status"}}, true)
	for _, s := range []string{"3 on the box: any that differ are REPLACED (--force)", "notes, status on the box: moved aside, not deleted"} {
		if !strings.Contains(used, s) {
			t.Errorf("plan lacks %q:\n%s", s, used)
		}
	}
}
