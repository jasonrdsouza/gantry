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
