package fakegh

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// Probe stands in, as an http.Client's Transport, for the hosts a provider probe asks. A host it was not told of does
// not answer at all.
type Probe struct {
	mu    sync.Mutex
	hosts map[string]*probeHost
	calls []string
}

type probeHost struct {
	gitlab, ghe         map[string]bool
	status              int
	gitlabUser, gheUser [2]string
	// private is the token the host's projects answer to; without it they are 404
	private string
}

// NewProbe is a Probe that knows no host.
func NewProbe() *Probe { return &Probe{hosts: map[string]*probeHost{}} }

func (p *Probe) host(name string) *probeHost {
	p.mu.Lock()
	defer p.mu.Unlock()
	h, ok := p.hosts[name]
	if !ok {
		h = &probeHost{gitlab: map[string]bool{}, ghe: map[string]bool{}}
		p.hosts[name] = h
	}
	return h
}

// GitLab makes host a GitLab instance with these projects.
func (p *Probe) GitLab(host string, projects ...string) {
	h := p.host(host)
	for _, pr := range projects {
		h.gitlab[pr] = true
	}
}

// GHE makes host a GitHub Enterprise server with these repos.
func (p *Probe) GHE(host string, repos ...string) {
	h := p.host(host)
	for _, r := range repos {
		h.ghe[r] = true
	}
}

// GitLabUser makes host's GET /api/v4/user answer tok with login.
func (p *Probe) GitLabUser(host, tok, login string) { p.host(host).gitlabUser = [2]string{tok, login} }

// GHEUser makes host's GET /api/v3/user answer tok with login.
func (p *Probe) GHEUser(host, tok, login string) { p.host(host).gheUser = [2]string{tok, login} }

// Private makes host's projects answer only to tok, and no other request may carry a token.
func (p *Probe) Private(host, tok string) { p.host(host).private = tok }

// Up makes host answer 404 to everything.
func (p *Probe) Up(host string) { p.host(host) }

// Status makes host answer every request with this status.
func (p *Probe) Status(host string, code int) { p.host(host).status = code }

// Calls are the requests made so far, as "host /path".
func (p *Probe) Calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// Client is an HTTP client that asks this Probe.
func (p *Probe) Client() *http.Client { return &http.Client{Transport: p} }

// RoundTrip answers as the host asked would.
func (p *Probe) RoundTrip(req *http.Request) (*http.Response, error) {
	auth := req.Header.Get("Authorization")
	p.mu.Lock()
	p.calls = append(p.calls, req.URL.Host+" "+req.URL.EscapedPath())
	h, ok := p.hosts[req.URL.Host]
	p.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("dial tcp: lookup %s: no such host", req.URL.Host)
	}
	if path := req.URL.EscapedPath(); auth != "" && path != "/api/v4/user" && path != "/api/v3/user" && (h.private == "" || auth != "Bearer "+h.private) {
		return nil, fmt.Errorf("probe sent a token to %s", req.URL.Host)
	}
	if h.status != 0 {
		return reply(req, h.status, `{"message":"unavailable"}`), nil
	}
	path := req.URL.EscapedPath()
	if h.private != "" && auth != "Bearer "+h.private && path != "/api/v4/user" && path != "/api/v3/user" {
		return reply(req, 404, `{"message":"404 Project Not Found"}`), nil
	}
	user := func(u [2]string, field string) *http.Response {
		if u[0] == "" || auth != "Bearer "+u[0] {
			return reply(req, 401, `{"message":"401 Unauthorized"}`)
		}
		return reply(req, 200, fmt.Sprintf(`{%q:%q}`, field, u[1]))
	}
	switch {
	case path == "/api/v4/user":
		if h.gitlabUser[0] != "" {
			return user(h.gitlabUser, "username"), nil
		}
	case path == "/api/v3/user":
		if h.gheUser[0] != "" {
			return user(h.gheUser, "login"), nil
		}
	case strings.HasPrefix(path, "/api/v4/projects/"):
		name, _ := url.PathUnescape(strings.TrimPrefix(path, "/api/v4/projects/"))
		if h.gitlab[name] {
			return reply(req, 200, fmt.Sprintf(`{"id":1,"path_with_namespace":%q}`, name)), nil
		}
	case strings.HasPrefix(path, "/api/v3/repos/"):
		name := strings.TrimPrefix(path, "/api/v3/repos/")
		if h.ghe[name] {
			return reply(req, 200, fmt.Sprintf(`{"id":1,"full_name":%q}`, name)), nil
		}
	}
	return reply(req, 404, `{"message":"Not Found"}`), nil
}

func reply(req *http.Request, code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Status:     http.StatusText(code),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(body)),
		Request:    req,
	}
}
