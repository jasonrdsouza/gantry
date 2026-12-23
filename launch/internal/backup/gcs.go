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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// GCS uploads to a Cloud Storage bucket with two plain HTTP calls (D5, no
// Google SDK or CLI): an access token for the service account whose key is
// [backup] credentials_file, then a single-request upload, which needs only
// storage.objects.create. The token comes from signing a short-lived JWT
// with the key and trading it at Google's token endpoint (RFC 7523), so it
// works the same on any host: no metadata server, nothing GCP-specific but
// the bucket (D71).
type GCS struct {
	Bucket string
	// KeyFile is the service-account key JSON, read on each upload.
	KeyFile string
	// API is the storage endpoint and TokenURL, when set, overrides the
	// key's token_uri; tests point them at a fake.
	API      string
	TokenURL string
	Client   *http.Client
	// Wait is the pause before each retry.
	Wait []time.Duration
	Now  func() time.Time
	// Out gets a line per retry, so a slow upload says why; nil discards.
	Out io.Writer
}

func NewGCS(bucket, keyFile string) *GCS {
	return &GCS{
		Bucket:  bucket,
		KeyFile: keyFile,
		API:     "https://storage.googleapis.com",
		Client:  &http.Client{Timeout: 30 * time.Minute},
		Wait:    []time.Duration{5 * time.Second, 30 * time.Second},
		Now:     time.Now,
	}
}

func (g *GCS) Where(object string) string { return "gs://" + g.Bucket + "/" + object }

// serviceAccountKey is the part of a key file (from `gcloud iam
// service-accounts keys create`) the token exchange needs.
type serviceAccountKey struct {
	Type         string `json:"type"`
	ClientEmail  string `json:"client_email"`
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
	TokenURI     string `json:"token_uri"`
}

// The scope the token asks for. There's no create-only scope; what the
// account may actually do is set by its IAM role (objectCreator: create,
// not read or delete).
const storageScope = "https://www.googleapis.com/auth/devstorage.read_write"

func (g *GCS) readKey() (*serviceAccountKey, *rsa.PrivateKey, error) {
	b, err := os.ReadFile(g.KeyFile)
	if err != nil {
		return nil, nil, err
	}
	var k serviceAccountKey
	if err := json.Unmarshal(b, &k); err != nil || k.Type != "service_account" || k.ClientEmail == "" || k.PrivateKey == "" {
		return nil, nil, fmt.Errorf("%s isn't a service-account key file (type service_account, with client_email and private_key)", g.KeyFile)
	}
	block, _ := pem.Decode([]byte(k.PrivateKey))
	if block == nil {
		return nil, nil, fmt.Errorf("%s: private_key isn't PEM", g.KeyFile)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: private_key: %w", g.KeyFile, err)
	}
	rk, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, nil, fmt.Errorf("%s: private_key isn't an RSA key", g.KeyFile)
	}
	if k.TokenURI == "" {
		k.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return &k, rk, nil
}

// RecordKeyType writes the upload key's type and size, e.g. RSA-2048, for
// the posture check backup-upload-key, which can't read secrets (D108).
func (g *GCS) RecordKeyType(file string) error {
	_, rk, err := g.readKey()
	if err != nil {
		return err
	}
	return os.WriteFile(file, []byte(fmt.Sprintf("RSA-%d\n", rk.N.BitLen())), 0o600)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// assertion is the signed JWT: "this key's account wants a storage token
// for the next hour", RS256 as Google requires.
func assertion(k *serviceAccountKey, rk *rsa.PrivateKey, aud string, now time.Time) (string, error) {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": k.PrivateKeyID})
	claims, _ := json.Marshal(map[string]any{
		"iss": k.ClientEmail, "scope": storageScope, "aud": aud,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	signing := b64(header) + "." + b64(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, rk, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + b64(sig), nil
}

func (g *GCS) token(ctx context.Context) (string, error) {
	k, rk, err := g.readKey()
	if err != nil {
		return "", permanent{err}
	}
	aud := k.TokenURI
	endpoint := aud
	if g.TokenURL != "" {
		endpoint = g.TokenURL
	}
	jwt, err := assertion(k, rk, aud, g.Now())
	if err != nil {
		return "", permanent{err}
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {jwt}}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := g.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("token endpoint: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		err := fmt.Errorf("token endpoint: %s: %s (key deleted or disabled? clock wrong?)", res.Status, oauthExcerpt(res.Body))
		if res.StatusCode == 429 || res.StatusCode >= 500 {
			return "", err
		}
		return "", permanent{err}
	}
	var t struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&t); err != nil || t.AccessToken == "" {
		return "", fmt.Errorf("token endpoint: no access token in the reply")
	}
	return t.AccessToken, nil
}

// permanent marks an error a retry can't fix: a bad key file, or a key
// Google refused.
type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

// oauthExcerpt is a token error: {"error":"invalid_grant","error_description":"..."}.
func oauthExcerpt(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 4096))
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		return strings.TrimSuffix(e.Error+": "+e.Description, ": ")
	}
	return excerpt(strings.NewReader(string(b)))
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
		if g.Out != nil {
			fmt.Fprintf(g.Out, "upload %s: attempt %d failed (%v); retrying in %s\n", object, attempt+1, err, g.Wait[attempt])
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
		var p permanent
		return !errors.As(err, &p), err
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
