package main

import (
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// TestWritePreview renders the samples to files for screenshots. Run with
// PREVIEW_DIR set; skipped otherwise.
func TestWritePreview(t *testing.T) {
	dir := os.Getenv("PREVIEW_DIR")
	if dir == "" {
		t.Skip("PREVIEW_DIR not set")
	}
	now := func() time.Time { return time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC) }
	for _, name := range []string{"status", "ok"} {
		rec := httptest.NewRecorder()
		handler("testdata/"+name+".json", "testdata/posture", now).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		os.WriteFile(dir+"/"+name+".html", rec.Body.Bytes(), 0o644)
	}
	rec := httptest.NewRecorder()
	handler("testdata/status.json", "testdata/posture", now).ServeHTTP(rec, httptest.NewRequest("GET", "/posture", nil))
	os.WriteFile(dir+"/posture.html", rec.Body.Bytes(), 0o644)
}
