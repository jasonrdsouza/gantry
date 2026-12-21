package syncer

import (
	"testing"
	"time"
)

func TestParseUnit(t *testing.T) {
	u := parseUnit("ActiveState=active\nMemoryCurrent=1937408\nMemoryMax=infinity\nNRestarts=3\nActiveEnterTimestamp=@1765217104\n")
	if u.State != "active" || u.Memory != 1937408 || u.MemoryMax != 0 || u.Restarts != 3 || !u.Since.Equal(time.Unix(1765217104, 0)) {
		t.Errorf("%+v", u)
	}
	if u := parseUnit("ActiveState=inactive\nMemoryCurrent=[not set]\nMemoryMax=536870912\nNRestarts=0\nActiveEnterTimestamp=\n"); u.Memory != 0 || u.MemoryMax != 536870912 || !u.Since.IsZero() {
		t.Errorf("unset fields: %+v", u)
	}
}

func TestSourceRepo(t *testing.T) {
	for src, want := range map[string]string{
		"github.com/jasonrdsouza/gantry/experiments/status@main": "github.com/jasonrdsouza/gantry",
		"github.com/example/moonshots/hello":                     "github.com/example/moonshots",
		"github.com/example/moonshots@dev":                       "github.com/example/moonshots",
		"gitlab.com/example/moonshots/hello@main":                "",
		"github.com/justowner":                                   "",
	} {
		if got := sourceRepo(src); got != want {
			t.Errorf("sourceRepo(%q) = %q, want %q", src, got, want)
		}
	}
}

func TestParseRun(t *testing.T) {
	r, ok := parseRun("ActiveState=inactive\nResult=success\nInactiveExitTimestamp=@1797879501\nStateChangeTimestamp=@1797879509\n")
	if !ok || r.Result != "success" || r.End.Sub(r.Start) != 8*time.Second {
		t.Errorf("finished: %+v %v", r, ok)
	}
	if r, ok := parseRun("ActiveState=activating\nResult=success\nInactiveExitTimestamp=@1797879501\nStateChangeTimestamp=@1797879501\n"); !ok || !r.End.IsZero() {
		t.Errorf("running: %+v %v", r, ok)
	}
	if r, ok := parseRun("ActiveState=failed\nResult=exit-code\nInactiveExitTimestamp=@1797879501\nStateChangeTimestamp=@1797879509\n"); !ok || r.End.IsZero() || r.Result != "exit-code" {
		t.Errorf("failed: %+v %v", r, ok)
	}
	if _, ok := parseRun("ActiveState=inactive\nResult=success\nInactiveExitTimestamp=\nStateChangeTimestamp=\n"); ok {
		t.Error("never ran in this boot, yet reported a run")
	}
}

func TestParseBootc(t *testing.T) {
	b, ok := parseBootc([]byte(`{"status":{"booted":{"image":{"version":"20261208.e110876","timestamp":"2026-12-08T17:57:01.643670858Z"}},"staged":null,"rollback":{"image":{"version":"20261208.64e772f"}}}}`))
	if !ok || b.Built.IsZero() || b.Staged != "" || b.Rollback != "20261208.64e772f" {
		t.Errorf("%+v %v", b, ok)
	}
	b, _ = parseBootc([]byte(`{"status":{"booted":{"image":{"version":"a"}},"staged":{"image":{"version":"20261209.abc1234"}},"rollback":null}}`))
	if b.Staged != "20261209.abc1234" || b.Rollback != "" {
		t.Errorf("staged: %+v", b)
	}
	if _, ok := parseBootc([]byte("not json")); ok {
		t.Error("garbage parsed")
	}
}
