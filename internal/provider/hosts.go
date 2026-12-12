package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/meop/gitbin/internal/ghapi"
	"github.com/meop/gitbin/internal/httpc"
	"github.com/meop/gitbin/internal/token"
	"github.com/meop/golie/manifest"
)

// ProbeClient is the anonymous HTTP client probes use, a var so a test can swap it.
var ProbeClient = &http.Client{Timeout: 15 * time.Second}

// ErrNoProvider is a host where neither a GitLab nor a GitHub Enterprise API answered.
var ErrNoProvider = errors.New("no supported provider answers there")

var builtin = map[string]string{
	"github.com": GitHub,
	"gitlab.com": GitLab,
}

// Hosts answers which provider a host speaks: built in, the registry's [host] tables, the manifest's host map, then a
// probe. A known host is one the first three answer. A probe lasts for this run; Remember keeps it in the manifest.
type Hosts struct {
	// Registry is host to provider, from the registry's [host] tables.
	Registry map[string]string
	// Conflicts are the hosts the registry's files disagree on: unusable, neither known nor in the order.
	Conflicts map[string]error
	// Manifest is the manifest whose host map is the third answer.
	Manifest *manifest.Manifest

	mu     sync.Mutex
	probed map[string]string
}

// ValidHost rejects a host with a port: a hostname also names its token file.
func ValidHost(host string) error {
	if host == "" {
		return fmt.Errorf("empty host")
	}
	if strings.Contains(host, ":") {
		return fmt.Errorf("host %q has a port, which is not supported", host)
	}
	return nil
}

// Conflict is the error of a host the registry's files disagree on, or nil. Built-in hosts never conflict.
func (h *Hosts) Conflict(host string) error {
	if _, ok := builtin[host]; ok {
		return nil
	}
	return h.Conflicts[host]
}

// Known is the provider a host is known to speak, without a probe.
func (h *Hosts) Known(host string) (string, bool) {
	if p, ok := builtin[host]; ok {
		return p, true
	}
	if h.Conflicts[host] != nil {
		return "", false
	}
	if p, ok := h.Registry[host]; ok && p != "" {
		return p, true
	}
	if h.Manifest != nil {
		if e, ok := h.Manifest.Hosts[host]; ok && e.Provider != "" {
			return e.Provider, true
		}
	}
	return "", false
}

// Order is every known host: github.com, gitlab.com, then the others by name.
func (h *Hosts) Order() []string {
	set := map[string]bool{}
	for host := range h.Registry {
		set[host] = true
	}
	if h.Manifest != nil {
		for host := range h.Manifest.Hosts {
			set[host] = true
		}
	}
	var others []string
	for host := range set {
		if _, ok := builtin[host]; !ok {
			if _, known := h.Known(host); known {
				others = append(others, host)
			}
		}
	}
	slices.Sort(others)
	return append([]string{"github.com", "gitlab.com"}, others...)
}

// Provider is the provider host speaks, probing an unknown host for the project at path. A host with a port is turned
// away.
func (h *Hosts) Provider(ctx context.Context, host, path string) (string, error) {
	if err := ValidHost(host); err != nil {
		return "", err
	}
	if err := h.Conflict(host); err != nil {
		return "", err
	}
	if p, ok := h.Known(host); ok {
		return p, nil
	}
	h.mu.Lock()
	p, ok := h.probed[host]
	h.mu.Unlock()
	if ok {
		return p, nil
	}
	p, err := Probe(ctx, ProbeClient, host, path)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	if h.probed == nil {
		h.probed = map[string]string{}
	}
	h.probed[host] = p
	h.mu.Unlock()
	return p, nil
}

// Found keeps what a probe found for host for this run.
func (h *Hosts) Found(host, provider string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.probed == nil {
		h.probed = map[string]string{}
	}
	h.probed[host] = provider
}

// Remember records in m the provider a probe found for host. A host already known or never probed is left out.
func (h *Hosts) Remember(m *manifest.Manifest, host string) {
	if _, known := h.Known(host); known {
		return
	}
	h.mu.Lock()
	p, ok := h.probed[host]
	h.mu.Unlock()
	if !ok {
		return
	}
	if m.Hosts == nil {
		m.Hosts = map[string]manifest.Host{}
	}
	m.Hosts[host] = manifest.Host{Provider: p}
}

// Probe asks host's GitLab API, then its GitHub Enterprise API, about the project at path. A host neither answers is
// ErrNoProvider; a failure to answer is returned instead, since the host may only be down. Only the host's own token
// is sent, so a private instance can be probed.
func Probe(ctx context.Context, client *http.Client, host, path string) (string, error) {
	if err := ValidHost(host); err != nil {
		return "", err
	}
	tok, _ := token.Lookup(host, "")
	prov, _, err := probe(ctx, client, host, tok, [2]probeTarget{
		{GitLab, "https://" + host + "/api/v4/projects/" + url.PathEscape(path), "path_with_namespace"},
		{GitHub, ghapi.EnterpriseAPI(host) + "repos/" + path, "full_name"},
	})
	return prov, err
}

// ProbeUser is Probe with no project: it asks each API's user endpoint with tok and returns the provider and login.
func ProbeUser(ctx context.Context, client *http.Client, host, tok string) (provider, login string, err error) {
	if err := ValidHost(host); err != nil {
		return "", "", err
	}
	return probe(ctx, client, host, tok, [2]probeTarget{
		{GitLab, "https://" + host + "/api/v4/user", "username"},
		{GitHub, ghapi.EnterpriseAPI(host) + "user", "login"},
	})
}

type probeTarget struct{ provider, url, field string }

func probe(ctx context.Context, client *http.Client, host, tok string, targets [2]probeTarget) (string, string, error) {
	var failed error
	for _, c := range targets {
		val, err := probeOne(ctx, client, c.url, c.field, tok)
		if val != "" {
			return c.provider, val, nil
		}
		if err != nil && failed == nil {
			failed = err
		}
	}
	if failed != nil {
		return "", "", fmt.Errorf("%s: %w", host, failed)
	}
	return "", "", fmt.Errorf("%s: %w", host, ErrNoProvider)
}

// probeOne returns field of the JSON answer, "" for a no; an error only when the host failed to answer.
func probeOne(ctx context.Context, client *http.Client, u, field, tok string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gitbin")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client = noRedirectToken(client)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusOK:
		var body map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return "", nil
		}
		s, _ := body[field].(string)
		return s, nil
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && resp.Header.Get("RateLimit-Remaining") == "0",
		resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0":
		return "", &httpc.RateLimitError{Host: req.URL.Host, Reset: httpc.ResetTime(resp.Header, time.Now()), Token: tok != ""}
	case resp.StatusCode >= 500:
		return "", fmt.Errorf("HTTP %d (%s)", resp.StatusCode, resp.Request.URL.Path)
	}
	return "", nil
}

// noRedirectToken keeps a token on its host across redirects.
func noRedirectToken(client *http.Client) *http.Client {
	c := *client
	c.CheckRedirect = httpc.CheckRedirect
	return &c
}
