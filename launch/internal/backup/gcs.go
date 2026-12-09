package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// GCS uploads to a Cloud Storage bucket with two plain HTTP calls (D5, no
// Google SDK or CLI): a token for the VM's attached service account from
// the metadata server, then a single-request upload, which needs only
// storage.objects.create.
type GCS struct {
	Bucket string
	// Metadata and API are the endpoints; tests point them at a fake.
	Metadata string
	API      string
	Client   *http.Client
	// Wait is the pause before each retry.
	Wait []time.Duration
}

func NewGCS(bucket string) *GCS {
	return &GCS{
		Bucket:   bucket,
		Metadata: "http://metadata.google.internal",
		API:      "https://storage.googleapis.com",
		Client:   &http.Client{Timeout: 30 * time.Minute},
		Wait:     []time.Duration{5 * time.Second, 30 * time.Second},
	}
}

func (g *GCS) Where(object string) string { return "gs://" + g.Bucket + "/" + object }

func (g *GCS) token(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET",
		g.Metadata+"/computeMetadata/v1/instance/service-accounts/default/token", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	res, err := g.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("metadata server: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("metadata server: %s: %s (is a service account attached to the VM?)", res.Status, excerpt(res.Body))
	}
	var t struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&t); err != nil || t.AccessToken == "" {
		return "", fmt.Errorf("metadata server: no access token in the reply")
	}
	return t.AccessToken, nil
}

// Put uploads file as object, retrying on network errors, 429 and 5xx.
// ifGenerationMatch=0 means it never overwrites: the box couldn't anyway
// (it can't delete), and the precondition makes a retry after a lost reply
// safe, since that object is then already there.
func (g *GCS) Put(ctx context.Context, object, file string) error {
	var last error
	for attempt := 0; ; attempt++ {
		retry, err := g.put(ctx, object, file)
		if err == nil {
			return nil
		}
		if attempt > 0 && strings.HasPrefix(err.Error(), "412") {
			return nil // an earlier attempt landed; only its reply was lost
		}
		last = err
		if !retry || attempt >= len(g.Wait) {
			return last
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(g.Wait[attempt]):
		}
	}
}

func (g *GCS) put(ctx context.Context, object, file string) (retry bool, err error) {
	tok, err := g.token(ctx)
	if err != nil {
		return true, err
	}
	f, err := os.Open(file)
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	q := url.Values{"uploadType": {"media"}, "name": {object}, "ifGenerationMatch": {"0"}}
	req, err := http.NewRequestWithContext(ctx, "POST",
		g.API+"/upload/storage/v1/b/"+url.PathEscape(g.Bucket)+"/o?"+q.Encode(), f)
	if err != nil {
		return false, err
	}
	req.ContentLength = st.Size()
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := g.Client.Do(req)
	if err != nil {
		return true, err
	}
	defer res.Body.Close()
	if res.StatusCode == 200 {
		return false, nil
	}
	err = fmt.Errorf("%s: %s", res.Status, excerpt(res.Body))
	return res.StatusCode == 429 || res.StatusCode >= 500, err
}

// excerpt is the start of an error reply: Cloud Storage explains a 403
// (which permission is missing) in its JSON body.
func excerpt(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 4096))
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}
