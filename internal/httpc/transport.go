package httpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Options say what a Transport is for.
type Options struct {
	// Host is the host's name, as a message gives it.
	Host string
	// Authority is the host:port the token is for; a request elsewhere is sent without it.
	Authority string
	// Token is sent as a Bearer to Authority; "" sends nothing.
	Token string
	// CacheDir is where answers are kept for conditional requests; "" keeps none.
	CacheDir string
	// Base is the transport underneath; http.DefaultTransport when nil.
	Base http.RoundTripper
}

type ttlKey struct{}

// WithTTL uses answers younger than ttl without asking the host; older ones are revalidated with If-None-Match.
func WithTTL(ctx context.Context, ttl time.Duration) context.Context {
	return context.WithValue(ctx, ttlKey{}, ttl)
}

// maxCached is sized for API answers, not downloads.
const maxCached = 8 << 20

var (
	gatesMu sync.Mutex
	gates   = map[string]*gate{}
)

// once a host has turned requests away, every request to it fails with the same error until it resets
type gate struct {
	mu    sync.Mutex
	err   *RateLimitError
	until time.Time
}

const unknownReset = time.Minute

func gateFor(o Options) *gate {
	key := o.CacheDir + "\x00" + o.Authority + "\x00" + fmt.Sprint(o.Token != "")
	gatesMu.Lock()
	defer gatesMu.Unlock()
	g, ok := gates[key]
	if !ok {
		g = &gate{}
		gates[key] = g
	}
	return g
}

func (g *gate) blocked() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.err == nil {
		return nil
	}
	if !time.Now().Before(g.until) {
		g.err = nil
		return nil
	}
	return g.err
}

func (g *gate) close(host string, token bool, resp *http.Response) {
	limited := Limited(resp.StatusCode, resp.Header, "") || resp.StatusCode < 300 && Exhausted(resp.Header)
	if !limited {
		return
	}
	reset := ResetTime(resp.Header, time.Now())
	// a 200 that used the last request makes no stop unless it says when the limit ends
	if resp.StatusCode < 300 && reset.IsZero() {
		return
	}
	until := reset
	if until.IsZero() {
		until = time.Now().Add(unknownReset)
	}
	g.mu.Lock()
	g.err = &RateLimitError{Host: host, Reset: reset, Token: token}
	g.until = until
	g.mu.Unlock()
}

type transport struct {
	o    Options
	base http.RoundTripper
	gate *gate
}

// NewTransport is the RoundTripper for one host's API.
func NewTransport(o Options) http.RoundTripper {
	base := o.Base
	if base == nil {
		base = http.DefaultTransport
	}
	return &transport{o: o, base: base, gate: gateFor(o)}
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.gate.blocked(); err != nil {
		return nil, err
	}
	req = req.Clone(req.Context())
	req.Header.Del("Authorization")
	if t.o.Token != "" && req.URL.Host == t.o.Authority {
		req.Header.Set("Authorization", "Bearer "+t.o.Token)
	}
	var resp *http.Response
	var err error
	if t.cacheable(req) {
		resp, err = t.conditional(req)
	} else {
		resp, err = t.base.RoundTrip(req)
	}
	if err != nil {
		return nil, err
	}
	t.gate.close(t.o.Host, t.o.Token != "", resp)
	return resp, nil
}

func (t *transport) cacheable(req *http.Request) bool {
	return t.o.CacheDir != "" && req.Method == http.MethodGet && !strings.Contains(req.Header.Get("Accept"), "octet-stream")
}

// A kept answer replays pagination headers, which a caller reads for the next page, and the ETag.
var replayed = []string{"X-Next-Page", "X-Prev-Page", "X-Page", "X-Per-Page", "X-Total", "X-Total-Pages", "Link", "Etag"}

type entry struct {
	Header      http.Header `json:"header,omitempty"`
	ETag        string      `json:"etag"`
	ContentType string      `json:"content_type"`
	Saved       time.Time   `json:"saved"`
	Body        []byte      `json:"body"`
}

func (t *transport) path(req *http.Request) string {
	sum := sha256.Sum256([]byte(req.URL.String() + "\x00" + req.Header.Get("Accept") + "\x00" + req.Header.Get("Authorization")))
	key := hex.EncodeToString(sum[:])
	return filepath.Join(t.o.CacheDir, "etag", key[:2], key[2:])
}

func (t *transport) load(path string) *entry {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var e entry
	if json.Unmarshal(data, &e) != nil || e.ETag == "" {
		return nil
	}
	return &e
}

func (t *transport) store(path string, e *entry) {
	data, err := json.Marshal(e)
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(path), 0755) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".etag-*")
	if err != nil {
		return
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return
	}
	if tmp.Close() != nil {
		return
	}
	_ = os.Rename(tmp.Name(), path)
}

func keep(h http.Header) http.Header {
	out := http.Header{}
	for _, name := range replayed {
		if v := h.Values(name); len(v) > 0 {
			out[http.CanonicalHeaderKey(name)] = v
		}
	}
	return out
}

func answer(req *http.Request, e *entry, h http.Header) *http.Response {
	out := http.Header{}
	maps.Copy(out, h)
	out.Del("Content-Length")
	out.Set("Content-Type", e.ContentType)
	maps.Copy(out, e.Header)
	out.Set("Etag", e.ETag)
	return &http.Response{
		Status:        "200 OK",
		StatusCode:    http.StatusOK,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        out,
		Body:          io.NopCloser(bytes.NewReader(e.Body)),
		ContentLength: int64(len(e.Body)),
		Request:       req,
	}
}

func (t *transport) conditional(req *http.Request) (*http.Response, error) {
	path := t.path(req)
	e := t.load(path)
	if e != nil {
		if ttl, ok := req.Context().Value(ttlKey{}).(time.Duration); ok && ttl > 0 && time.Since(e.Saved) < ttl {
			return answer(req, e, nil), nil
		}
		req.Header.Set("If-None-Match", e.ETag)
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusNotModified && e != nil:
		_ = resp.Body.Close()
		e.Saved = time.Now()
		if e.Header == nil {
			e.Header = http.Header{}
		}
		maps.Copy(e.Header, keep(resp.Header))
		t.store(path, e)
		return answer(req, e, resp.Header), nil
	case resp.StatusCode == http.StatusOK && resp.Header.Get("Etag") != "":
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxCached+1))
		if err != nil {
			_ = resp.Body.Close()
			return nil, err
		}
		if len(body) > maxCached {
			resp.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(body), resp.Body), resp.Body}
			return resp, nil
		}
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(body))
		t.store(path, &entry{Header: keep(resp.Header), ETag: resp.Header.Get("Etag"), ContentType: resp.Header.Get("Content-Type"), Saved: time.Now(), Body: body})
	}
	return resp, nil
}

// CheckRedirect follows a redirect to another host without any Authorization, and refuses one from https to http.
func CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	prev := via[len(via)-1]
	if prev.URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("refused a redirect from https to %s", req.URL.Scheme)
	}
	if req.URL.Host != via[0].URL.Host {
		req.Header.Del("Authorization")
	}
	return nil
}
