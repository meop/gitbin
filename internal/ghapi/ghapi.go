// Package ghapi is gitbin's one way to GitHub's API: go-gh's HTTP client with gitbin's own token for the host, never
// gh's config, keyring or binary.
//
// A token is optional and goes only to the host it is for. Without one, requests are anonymous, REST only, and
// answered from cache by conditional requests where they can be.
package ghapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"sync"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"

	"github.com/meop/gitbin/internal/httpc"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/gitbin/internal/token"
)

// Vars so a test can point them at a local server: the token is sent only to its host's API base authority.
var (
	BaseURL = "https://api.github.com/"
	Host    = "github.com"
	APIHost = "api.github.com"
)

// APIBase is the base URL of the REST API of a host speaking GitHub's, a var so a test can redirect it.
var APIBase = func(host string) string {
	if host == Host {
		return BaseURL
	}
	return EnterpriseAPI(host)
}

// EnterpriseAPI is a GitHub Enterprise host's REST API base: api.<tenant>.ghe.com for GHE.com, <host>/api/v3 for a
// server.
func EnterpriseAPI(host string) string {
	if tenant, ok := strings.CutSuffix(host, ".ghe.com"); ok {
		return "https://api." + tenant + ".ghe.com/"
	}
	return "https://" + host + "/api/v3/"
}

var (
	ErrRateLimited = httpc.ErrRateLimited
	ErrAuthFailed  = httpc.ErrAuthFailed
	ErrNotFound    = httpc.ErrNotFound
)

// Token is the token gitbin uses for a GitHub host and where it came from; "" for both when there is none.
func Token(host string) (string, token.Source) { return token.Lookup(host, token.GitHub) }

// User is the login tok belongs to on host.
func User(ctx context.Context, host, tok string) (string, error) {
	var u struct {
		Login string `json:"login"`
	}
	resp, err := send(ctx, host, tok, 0, http.MethodGet, APIBase(host)+"user", nil, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
		return "", fmt.Errorf("reading user: %w", err)
	}
	return u.Login, nil
}

// GetJSON decodes GitHub's answer to a GET of path, relative to BaseURL, into out.
func GetJSON(ctx context.Context, path string, out any) error {
	return GetJSONFor(ctx, Host, path, out)
}

// GetJSONFor is GetJSON to host's API, with host's token.
func GetJSONFor(ctx context.Context, host, path string, out any) error {
	resp, err := DoFor(ctx, host, http.MethodGet, path, nil, nil, 0)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	return nil
}

// GetRaw is the body GitHub answers a GET of path with, asked for as accept.
func GetRaw(ctx context.Context, path, accept string) ([]byte, error) {
	resp, err := Do(ctx, http.MethodGet, path, nil, map[string]string{"Accept": accept}, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(resp.Body)
}

// GraphQL posts query and returns the body whole, partial errors included. A ttl above zero answers from cache while
// an answer to the same query is younger than it. GitHub answers GraphQL only to a token.
func GraphQL(ctx context.Context, query string, ttl time.Duration) ([]byte, error) {
	body, err := json.Marshal(map[string]string{"query": query})
	if err != nil {
		return nil, err
	}
	resp, err := Do(ctx, http.MethodPost, "graphql", body, map[string]string{"Content-Type": "application/json"}, ttl)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(resp.Body)
}

// Download writes the release asset at this API path to w. The redirect to storage is followed without the token.
func Download(ctx context.Context, path string, w io.Writer) error {
	return DownloadFor(ctx, Host, path, w)
}

// DownloadFor is Download from host's API.
func DownloadFor(ctx context.Context, host, path string, w io.Writer) error {
	resp, err := DoFor(ctx, host, http.MethodGet, path, nil, map[string]string{"Accept": "application/octet-stream"}, 0)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, err = io.Copy(w, resp.Body)
	return err
}

// Do sends a request to github.com's API with its token, if any, and returns only a successful response; failures are
// ErrAuthFailed, a *httpc.RateLimitError or ErrNotFound where they are one. A ttl above zero answers a GET from cache
// while younger than it.
func Do(ctx context.Context, method, path string, body []byte, headers map[string]string, ttl time.Duration) (*http.Response, error) {
	return DoFor(ctx, Host, method, path, body, headers, ttl)
}

// DoFor is Do to host's API, with host's token and no other.
func DoFor(ctx context.Context, host, method, path string, body []byte, headers map[string]string, ttl time.Duration) (*http.Response, error) {
	url := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		url = APIBase(host) + strings.TrimPrefix(path, "/")
	}
	tok, src := Token(host)
	resp, err := send(ctx, host, tok, ttl, method, url, body, headers)
	if err != nil && tok != "" && errors.Is(err, ErrAuthFailed) {
		return nil, fmt.Errorf("%w; check the token from %s, or run `gitbin auth login %s` for a new one", err, src, host)
	}
	return resp, err
}

var (
	clientsMu sync.Mutex
	clients   = map[[5]string]*http.Client{}
)

func client(host, tok string, ttl time.Duration) (*http.Client, error) {
	base, err := neturl.Parse(APIBase(host))
	if err != nil {
		return nil, err
	}
	clientsMu.Lock()
	defer clientsMu.Unlock()
	cacheDir, err := store.HTTPCacheDir()
	if err != nil {
		return nil, err
	}
	key := [5]string{host, base.Host, tok, ttl.String(), cacheDir}
	if c, ok := clients[key]; ok {
		return c, nil
	}
	// go-gh gets a stand-in for the token, which keeps it from reading gh's config and still keys its cache by token; the
	// transport sends the real one.
	c, err := api.NewHTTPClient(api.ClientOptions{
		Host:      host,
		APIHost:   base.Hostname(),
		AuthToken: standIn(tok),
		Transport: httpc.NewTransport(httpc.Options{
			Host: host, Authority: base.Host, Token: tok, CacheDir: cacheDir, Base: http.DefaultTransport,
		}),
		EnableCache:   ttl > 0,
		CacheTTL:      ttl,
		CacheDir:      cacheDir,
		CheckRedirect: httpc.CheckRedirect,
		LogIgnoreEnv:  true,
		Headers:       map[string]string{"Accept": "application/vnd.github+json", "User-Agent": "gitbin"},
	})
	if err != nil {
		return nil, err
	}
	clients[key] = c
	return c, nil
}

// never the token itself
func standIn(tok string) string {
	if tok == "" {
		return "anonymous"
	}
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:8])
}

func send(ctx context.Context, host, tok string, ttl time.Duration, method, url string, body []byte, headers map[string]string) (*http.Response, error) {
	c, err := client(host, tok, ttl)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	if ttl > 0 {
		ctx = httpc.WithTTL(ctx, ttl)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	return nil, statusError(host, tok != "", resp)
}

func statusError(host string, token bool, resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var msg struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &msg)
	text := msg.Message
	if text == "" {
		text = strings.TrimSpace(string(data))
	}
	return httpc.StatusError(host, token, resp.StatusCode, resp.Header, resp.Request.URL.Path, text)
}
