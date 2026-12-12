// Package fakegitlab is a GitLab API a test stands up in place of the real one. New answers as gitlab.com; Host gives
// a self-managed instance on the same server, kept apart. A token is taken only as a Bearer.
package fakegitlab

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/meop/gitbin/internal/gitlab"
)

// Token is the token the fake takes; any other is turned away with a 401.
const Token = "fakegitlab-token"

// Asset is one file of a release, which the release links to.
type Asset struct {
	Name string
	Body []byte
	// Redirect sends a download to another server, where the token must not follow.
	Redirect string
	// HTML makes a download answer a web page, as a private file's link does to a visitor with no access.
	HTML bool
}

// Link is a release link that is not one of the assets.
type Link struct {
	Name, URL, Type string
}

// Release is one release of a project.
type Release struct {
	Tag string
	// Upcoming is a release dated in the future.
	Upcoming bool
	Assets   []Asset
	// Links are further links, which are not served.
	Links []Link
}

// Server is the fake. Its fields may be set before and between requests.
type Server struct {
	*httptest.Server

	mu sync.Mutex
	// Releases are each project's ("group/sub/project"), newest first.
	Releases map[string][]Release
	// Tags are each project's tags that have no release.
	Tags map[string][]string
	// Token is the token the server takes; Open answers a request with none, as for a public project.
	Token string
	Open  bool
	// Fail, when it returns a status above zero, answers the request with that status and body first.
	Fail func(r *http.Request) (int, string)
	// FailHeaders are the headers a Fail answer carries.
	FailHeaders http.Header
	// Headers are sent with every answer.
	Headers http.Header
	// NotModified counts the requests answered 304.
	NotModified int
	// Auth is every Authorization header the server was sent.
	Auth  []string
	calls []string

	host  string
	hosts map[string]*Server
}

// New starts a fake GitLab as gitlab.com for this test and points gitbin's GitLab provider at it.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{Releases: map[string][]Release{}, Tags: map[string][]string{}, Token: Token, Open: true}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	prev := gitlab.APIBase
	gitlab.APIBase = func(h string) string {
		if h == "gitlab.com" {
			return s.URL + "/api/v4/"
		}
		return s.URL + "/h/" + h + "/api/v4/"
	}
	t.Cleanup(func() { gitlab.APIBase = prev })
	t.Setenv("GITLAB_TOKEN", "")
	return s
}

// Host is the self-managed host with this name, served from the same server and kept apart.
func (s *Server) Host(name string) *Server {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.hosts[name]; ok {
		return h
	}
	h := &Server{Server: s.Server, host: name, Releases: map[string][]Release{}, Tags: map[string][]string{}, Token: Token, Open: true}
	if s.hosts == nil {
		s.hosts = map[string]*Server{}
	}
	s.hosts[name] = h
	return h
}

// Calls are the requests made so far, as "METHOD /escaped/path".
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// AddRelease puts a release at the front of project's, as the newest.
func (s *Server) AddRelease(project string, r Release) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Releases[project] = append([]Release{r}, s.Releases[project]...)
}

func (s *Server) prefix() string {
	if s.host == "" {
		return ""
	}
	return "/h/" + s.host
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if rest, ok := strings.CutPrefix(r.URL.EscapedPath(), "/h/"); ok {
		name, path, _ := strings.Cut(rest, "/")
		s.mu.Lock()
		h := s.hosts[name]
		s.mu.Unlock()
		if h == nil {
			notFound(w)
			return
		}
		r.URL.Path, _ = url.PathUnescape("/" + path)
		r.URL.RawPath = "/" + path
		h.serve(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := r.URL.EscapedPath()
	s.calls = append(s.calls, r.Method+" "+path)
	maps.Copy(w.Header(), s.Headers)
	if s.Fail != nil {
		if code, body := s.Fail(r); code > 0 {
			maps.Copy(w.Header(), s.FailHeaders)
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
			return
		}
	}
	auth := r.Header.Get("Authorization")
	if auth != "" {
		s.Auth = append(s.Auth, auth)
	}
	if auth != "" && auth != "Bearer "+s.Token || auth == "" && !s.Open {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "401 Unauthorized"})
		return
	}
	segs := strings.Split(strings.Trim(path, "/"), "/")
	for i := range segs {
		segs[i], _ = url.PathUnescape(segs[i])
	}
	switch {
	case len(segs) == 3 && segs[0] == "api" && segs[1] == "v4" && segs[2] == "user":
		if auth == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "401 Unauthorized"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"username": "tester"})
	case len(segs) >= 4 && segs[0] == "api" && segs[1] == "v4" && segs[2] == "projects":
		s.serveProject(w, r, segs[3], segs[4:])
	case len(segs) == 4 && segs[0] == "dl":
		s.serveDownload(w, r, segs[1], segs[2], segs[3])
	default:
		notFound(w)
	}
}

func (s *Server) serveProject(w http.ResponseWriter, r *http.Request, project string, rest []string) {
	releases, ok := s.Releases[project]
	if _, hasTags := s.Tags[project]; !ok && !hasTags {
		notFound(w)
		return
	}
	switch {
	case len(rest) == 0:
		writeJSON(w, http.StatusOK, map[string]any{"id": 1, "path_with_namespace": project})
	case len(rest) == 2 && rest[0] == "repository" && rest[1] == "tags":
		s.serveTags(w, r, project)
	case len(rest) == 3 && rest[0] == "releases" && rest[1] == "permalink" && rest[2] == "latest":
		for _, rel := range releases {
			if !rel.Upcoming {
				http.Redirect(w, r, fmt.Sprintf("%s/api/v4/projects/%s/releases/%s", s.prefix(), url.PathEscape(project), url.PathEscape(rel.Tag)), http.StatusFound)
				return
			}
		}
		notFound(w)
	case len(rest) == 2 && rest[0] == "releases":
		for _, rel := range releases {
			if rel.Tag == rest[1] {
				s.writeTagged(w, r, s.render(project, rel))
				return
			}
		}
		notFound(w)
	default:
		notFound(w)
	}
}

func (s *Server) serveTags(w http.ResponseWriter, r *http.Request, project string) {
	var names []string
	for _, rel := range s.Releases[project] {
		names = append(names, rel.Tag)
	}
	names = append(names, s.Tags[project]...)
	slices.Sort(names)
	names = slices.Compact(names)
	search := r.URL.Query().Get("search")
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if perPage <= 0 {
		perPage = 20
	}
	if page <= 0 {
		page = 1
	}
	var matched []map[string]any
	for _, name := range names {
		if prefix, anchored := strings.CutPrefix(search, "^"); anchored && !strings.HasPrefix(name, prefix) || !anchored && !strings.Contains(name, search) {
			continue
		}
		matched = append(matched, map[string]any{"name": name, "target": "0000000000000000000000000000000000000000"})
	}
	out := []map[string]any{}
	for i := (page - 1) * perPage; i < len(matched) && i < page*perPage; i++ {
		out = append(out, matched[i])
	}
	if page*perPage < len(matched) {
		w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
	}
	s.writeTagged(w, r, out)
}

func (s *Server) serveDownload(w http.ResponseWriter, r *http.Request, project, tag, name string) {
	for _, rel := range s.Releases[project] {
		if rel.Tag != tag {
			continue
		}
		for _, a := range rel.Assets {
			if a.Name != name {
				continue
			}
			if a.HTML {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = io.WriteString(w, "<html>sign in</html>")
				return
			}
			if a.Redirect != "" {
				http.Redirect(w, r, a.Redirect, http.StatusFound)
				return
			}
			_, _ = w.Write(a.Body)
			return
		}
	}
	notFound(w)
}

// GitLab's links have no size and no digest.
func (s *Server) render(project string, rel Release) map[string]any {
	links := []map[string]any{}
	id := 1
	add := func(name, u, typ string) {
		links = append(links, map[string]any{"id": id, "name": name, "url": u, "direct_asset_url": u, "external": false, "link_type": typ})
		id++
	}
	for _, a := range rel.Assets {
		add(a.Name, fmt.Sprintf("%s%s/dl/%s/%s/%s", s.URL, s.prefix(), url.PathEscape(project), url.PathEscape(rel.Tag), url.PathEscape(a.Name)), "other")
	}
	for _, l := range rel.Links {
		add(l.Name, l.URL, l.Type)
	}
	released := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if rel.Upcoming {
		released = time.Now().Add(240 * time.Hour)
	}
	return map[string]any{
		"tag_name": rel.Tag, "name": rel.Tag, "released_at": released, "upcoming_release": rel.Upcoming,
		"assets": map[string]any{"count": len(links), "sources": []any{}, "links": links},
	}
}

func (s *Server) writeTagged(w http.ResponseWriter, r *http.Request, v any) {
	body, _ := json.Marshal(v)
	sum := sha1.Sum(body)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		s.NotModified++
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func notFound(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotFound, map[string]string{"message": "404 Not Found"})
}
