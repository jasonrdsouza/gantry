package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// TestBrandCopies: the icons are copies of the repo's brand kit (go:embed
// can't reach outside this module), so a change to brand/ must be copied
// here too. Skipped where brand/ isn't checked out (the box builds this
// experiment from a sparse clone of experiments/status alone).
func TestBrandCopies(t *testing.T) {
	copies := map[string]string{
		"static/favicon.svg":          "../../brand/favicon.svg",
		"static/favicon.ico":          "../../brand/favicon.ico",
		"static/apple-touch-icon.png": "../../brand/png/apple-touch-icon.png",
		"static/icon-192.png":         "../../brand/png/icon-192.png",
		"static/icon-512.png":         "../../brand/png/icon-512.png",
	}
	if _, err := os.Stat("../../brand"); errors.Is(err, fs.ErrNotExist) {
		t.Skip("brand/ not checked out")
	}
	for copy, orig := range copies {
		a, err1 := os.ReadFile(copy)
		b, err2 := os.ReadFile(orig)
		if err1 != nil || err2 != nil || !bytes.Equal(a, b) {
			t.Errorf("%s differs from %s: copy it again (cp %s %s)", copy, orig, orig, copy)
		}
	}
}

func TestAssetsServed(t *testing.T) {
	now := func() time.Time { return time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC) }
	h := handler("testdata/ok.json", "testdata/posture", now)
	for path, ctype := range map[string]string{
		"/favicon.svg":              "image/svg+xml",
		"/apple-touch-icon.png":     "image/png",
		"/manifest.webmanifest":     "application/manifest+json",
		"/fonts/SpaceGrotesk.woff2": "font/woff2",
		"/icon-512.png":             "image/png",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), ctype) || rec.Header().Get("Cache-Control") != "public, max-age=86400" {
			t.Errorf("%s: %d %q %q", path, rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/manifest.webmanifest", nil))
	var m struct{ Icons []struct{ Src string } }
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || len(m.Icons) != 3 {
		t.Errorf("manifest: %v %+v", err, m)
	}
	for _, ic := range m.Icons {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest("GET", ic.Src, nil))
		if r.Code != 200 {
			t.Errorf("manifest icon %s: %d", ic.Src, r.Code)
		}
	}
	// Everything else is still the page's business.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/static/favicon.svg", nil))
	if rec.Code != 404 {
		t.Errorf("/static/ should not be served: %d", rec.Code)
	}
}
