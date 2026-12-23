package backup

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testKey is a service-account key file for a throwaway RSA key, plus the
// public half the fake token endpoint verifies with.
func testKey(t *testing.T) (string, *rsa.PublicKey) {
	t.Helper()
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(rk)
	key, _ := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "gantry-backup@p.iam.gserviceaccount.com",
		"private_key_id": "kid1", "token_uri": "https://oauth2.googleapis.com/token",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	f := filepath.Join(t.TempDir(), "gcs-backup.json")
	os.WriteFile(f, key, 0o600)
	return f, &rk.PublicKey
}

// checkAssertion is what Google checks: the grant type, an RS256 signature
// by the key, and the claims.
func checkAssertion(r *http.Request, pub *rsa.PublicKey, now time.Time) string {
	r.ParseForm()
	if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		return "grant_type"
	}
	parts := strings.Split(r.Form.Get("assertion"), ".")
	if len(parts) != 3 {
		return "not a JWT"
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) != nil {
		return "bad signature"
	}
	var h, c map[string]any
	hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
	cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
	json.Unmarshal(hb, &h)
	json.Unmarshal(cb, &c)
	if h["alg"] != "RS256" || h["kid"] != "kid1" {
		return "header " + string(hb)
	}
	if c["iss"] != "gantry-backup@p.iam.gserviceaccount.com" || c["aud"] != "https://oauth2.googleapis.com/token" ||
		c["scope"] != storageScope || c["iat"] != float64(now.Unix()) || c["exp"] != float64(now.Add(time.Hour).Unix()) {
		return "claims " + string(cb)
	}
	return ""
}

func fakeGCS(t *testing.T, upload http.HandlerFunc) (*GCS, *[]string) {
	t.Helper()
	keyFile, pub := testKey(t)
	now := time.Unix(1_800_000_000, 0)
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			if why := checkAssertion(r, pub, now); why != "" {
				w.WriteHeader(400)
				io.WriteString(w, `{"error":"invalid_grant","error_description":"`+why+`"}`)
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
	g := NewGCS("dsouza-lab-backups", keyFile)
	g.API, g.TokenURL, g.Wait = srv.URL, srv.URL+"/token", []time.Duration{0, 0}
	g.Now = func() time.Time { return now }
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
	var out strings.Builder
	g.Out = &out
	if err := g.Put(context.Background(), "o", archiveFile(t)); err == nil || !strings.HasPrefix(err.Error(), "503") {
		t.Errorf("err = %v", err)
	}
	if len(*log) != 3 {
		t.Errorf("%d attempts, want 3", len(*log))
	}
	if want := "upload o: attempt 1 failed (503 Service Unavailable: ); retrying in 0s\nupload o: attempt 2 failed (503 Service Unavailable: ); retrying in 0s\n"; out.String() != want {
		t.Errorf("retry lines %q", out.String())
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

func TestPutBadKeyFileIsNotRetried(t *testing.T) {
	g, log := fakeGCS(t, func(w http.ResponseWriter, r *http.Request) {})
	os.WriteFile(g.KeyFile, []byte(`{"type":"authorized_user"}`), 0o600)
	err := g.Put(context.Background(), "o", archiveFile(t))
	if err == nil || !strings.Contains(err.Error(), "isn't a service-account key file") || len(*log) != 0 {
		t.Errorf("err = %v after %d uploads", err, len(*log))
	}
	g.KeyFile = filepath.Join(t.TempDir(), "missing.json")
	if err := g.Put(context.Background(), "o", archiveFile(t)); err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Errorf("missing key: err = %v", err)
	}
}

func TestPutRefusedKeyIsNotRetried(t *testing.T) {
	g, log := fakeGCS(t, func(w http.ResponseWriter, r *http.Request) {})
	other, _ := testKey(t) // signed by a key Google doesn't know
	g.KeyFile = other
	tokens := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens++
		w.WriteHeader(400)
		io.WriteString(w, `{"error":"invalid_grant","error_description":"Invalid JWT Signature."}`)
	}))
	defer srv.Close()
	g.TokenURL = srv.URL
	err := g.Put(context.Background(), "o", archiveFile(t))
	want := "token endpoint: 400 Bad Request: invalid_grant: Invalid JWT Signature. (key deleted or disabled? clock wrong?)"
	if err == nil || err.Error() != want || tokens != 1 || len(*log) != 0 {
		t.Errorf("err = %v; %d token calls, %d uploads", err, tokens, len(*log))
	}
}

func TestPutTokenOutageIsRetried(t *testing.T) {
	g, log := fakeGCS(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) })
	real, n := g.TokenURL, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n++; n == 1 {
			w.WriteHeader(503)
			return
		}
		res, err := http.Post(real, r.Header.Get("Content-Type"), r.Body)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer res.Body.Close()
		w.WriteHeader(res.StatusCode)
		io.Copy(w, res.Body)
	}))
	defer srv.Close()
	g.TokenURL = srv.URL
	if err := g.Put(context.Background(), "o", archiveFile(t)); err != nil || len(*log) != 1 {
		t.Errorf("err = %v after %d uploads", err, len(*log))
	}
}

// Only the key's type is recorded, never any of the key.
func TestRecordKeyType(t *testing.T) {
	key, _ := testKey(t)
	out := filepath.Join(t.TempDir(), "upload-key-type")
	if err := NewGCS("b", key).RecordKeyType(out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "RSA-2048\n" {
		t.Errorf("recorded %q", b)
	}
	if err := NewGCS("b", out).RecordKeyType(out); err == nil {
		t.Error("a file that isn't a key was accepted")
	}
}
