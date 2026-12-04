package alert

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// errUndelivered means GitHub couldn't be reached or didn't accept the
// request. The caller queues the operation and retries it later.
var errUndelivered = errors.New("GitHub unreachable or request rejected")

// github is the small slice of the GitHub REST API that alerts use.
type github struct {
	base   string // https://api.github.com, or a test server
	repo   string // owner/name
	token  string
	client *http.Client
}

type issue struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	State       string `json:"state"`
	PullRequest any    `json:"pull_request,omitempty"`
}

func (g *github) do(method, path string, in, out any, want int) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, g.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %v", errUndelivered, method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%w: %s %s: HTTP %d: %s", errUndelivered, method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (g *github) getIssue(n int) (issue, error) {
	var is issue
	err := g.do("GET", fmt.Sprintf("/repos/%s/issues/%d", g.repo, n), nil, &is, 200)
	return is, err
}

func (g *github) openIssues() ([]issue, error) {
	var list []issue
	err := g.do("GET", "/repos/"+g.repo+"/issues?state=open&per_page=100", nil, &list, 200)
	return list, err
}

func (g *github) createIssue(title, body string) (int, error) {
	var is issue
	err := g.do("POST", "/repos/"+g.repo+"/issues",
		map[string]any{"title": title, "body": body, "labels": []string{"alert"}}, &is, 201)
	return is.Number, err
}

func (g *github) comment(n int, body string) error {
	return g.do("POST", fmt.Sprintf("/repos/%s/issues/%d/comments", g.repo, n), map[string]string{"body": body}, nil, 201)
}

func (g *github) close(n int) error {
	return g.do("PATCH", fmt.Sprintf("/repos/%s/issues/%d", g.repo, n),
		map[string]string{"state": "closed", "state_reason": "completed"}, nil, 200)
}

func newGitHub(base, repo, token string) *github {
	return &github{base: base, repo: repo, token: token, client: &http.Client{Timeout: 30 * time.Second}}
}
