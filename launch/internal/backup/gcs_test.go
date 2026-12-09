package backup

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeGCS(t *testing.T, upload http.HandlerFunc) (*GCS, *[]string) {
	t.Helper()
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/computeMetadata/v1/instance/service-accounts/default/token":
			if r.Header.Get("Metadata-Flavor") != "Google" {
				w.WriteHeader(403)
				return
			}
			io.WriteString(w, `{"access_token":"tok","expires_in":3599,"token_type":"Bearer"}`)
		case strings.HasPrefix(r.URL.Path, "/upload/storage/v1/b/"):
			log = append(log, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery+" "+r.Header.Get("Authorization"))
			upload(w, r)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	g := NewGCS("dsouza-lab-backups")
	g.Metadata, g.API, g.Wait = srv.URL, srv.URL, []time.Duration{0, 0}
	return g, &log
}

func archiveFile(t *testing.T) string {
	f := filepath.Join(t.TempDir(), "a.age")
	os.WriteFile(f, []byte("ciphertext"), 0o600)
	return f
}

func TestPut(t *testing.T) {
	var body string
	g, log := fakeGCS(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		io.WriteString(w, `{"name":"x"}`)
	})
	if err := g.Put(context.Background(), "logs/gantry-logs-1.tar.age", archiveFile(t)); err != nil {
		t.Fatal(err)
	}
	want := "POST /upload/storage/v1/b/dsouza-lab-backups/o?ifGenerationMatch=0&name=logs%2Fgantry-logs-1.tar.age&uploadType=media Bearer tok"
	if len(*log) != 1 || (*log)[0] != want || body != "ciphertext" {
		t.Errorf("requests %q body %q", *log, body)
	}
}

func TestPutRetriesThenGivesUp(t *testing.T) {
	g, log := fakeGCS(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	if err := g.Put(context.Background(), "o", archiveFile(t)); err == nil || !strings.HasPrefix(err.Error(), "503") {
		t.Errorf("err = %v", err)
	}
	if len(*log) != 3 {
		t.Errorf("%d attempts, want 3", len(*log))
	}
}

func TestPutForbiddenIsNotRetried(t *testing.T) {
	g, log := fakeGCS(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `{"error":{"code":403,"message":"gantry-backup@x does not have storage.objects.create access"}}`)
	})
	err := g.Put(context.Background(), "o", archiveFile(t))
	if err == nil || err.Error() != "403 Forbidden: gantry-backup@x does not have storage.objects.create access" || len(*log) != 1 {
		t.Errorf("err = %v after %d attempts", err, len(*log))
	}
}

func TestPutLostReplyIsSuccess(t *testing.T) {
	n := 0
	g, _ := fakeGCS(t, func(w http.ResponseWriter, r *http.Request) {
		if n++; n == 1 {
			w.WriteHeader(502) // landed, but the reply was lost
			return
		}
		w.WriteHeader(412)
	})
	if err := g.Put(context.Background(), "o", archiveFile(t)); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestPutExistingObjectFails(t *testing.T) {
	g, _ := fakeGCS(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(412) })
	if err := g.Put(context.Background(), "o", archiveFile(t)); err == nil {
		t.Error("an existing object on the first attempt should fail")
	}
}
