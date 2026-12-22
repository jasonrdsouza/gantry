package syncer

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func serverPort(t *testing.T, s *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHealthyDoesNotFollowRedirects(t *testing.T) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	exp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL, http.StatusFound)
		}
	}))
	defer exp.Close()
	port := serverPort(t, exp)
	if !(Host{}).Healthy(port, "/ok", 0) {
		t.Error("a 200 isn't healthy")
	}
	if (Host{}).Healthy(port, "/redirect", 0) {
		t.Error("a redirect counts as healthy")
	}
	if reached {
		t.Error("the redirect was followed")
	}
}

func TestTokenOnlyForGitHub(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g := &Git{TokenFile: token}
	// What git would send a server that asks for credentials.
	fill := func(protocol, host string) string {
		c := g.cmd("", "credential", "fill")
		c.Env = append(c.Env, "GIT_ASKPASS=", "SSH_ASKPASS=")
		c.Stdin = strings.NewReader("protocol=" + protocol + "\nhost=" + host + "\n\n")
		out, _ := c.Output() // fails when nothing has credentials
		return string(out)
	}
	if got := fill("https", "github.com"); !strings.Contains(got, "password=s3cret") {
		t.Errorf("github.com gets no token: %q", got)
	}
	for _, to := range [][2]string{{"https", "gitlab.com"}, {"https", "github.com.example.net"}, {"https", "evil.github.com"}, {"http", "github.com"}} {
		if got := fill(to[0], to[1]); strings.Contains(got, "s3cret") {
			t.Errorf("%s://%s gets the token", to[0], to[1])
		}
	}
}

func TestStalledGitGivesUp(t *testing.T) {
	stop := make(chan struct{})
	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	defer stalled.Close()
	defer close(stop)
	c := (&Git{}).cmd("", "ls-remote", stalled.URL+"/x.git")
	if env := strings.Join(c.Env, " "); !strings.Contains(env, "GIT_HTTP_LOW_SPEED_TIME=60") {
		t.Fatalf("no time limit set: %s", env)
	}
	c.Env = append(c.Env, "GIT_HTTP_LOW_SPEED_TIME=1") // the last one wins
	timer := time.AfterFunc(20*time.Second, func() { c.Process.Kill() })
	defer timer.Stop()
	out, err := c.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "too slow") {
		t.Errorf("want git's low-speed error, got %v: %s", err, out)
	}
}
