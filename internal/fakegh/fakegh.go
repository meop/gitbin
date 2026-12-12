// Package fakegh is a GitHub API a test stands up in place of the real one. New points gitbin's API client at it with
// a token it takes. Host gives a GitHub Enterprise host on the same server, which takes no token unless its Token is
// set. Probe stands in for the hosts a provider probe asks.
package fakegh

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

	"github.com/meop/gitbin/internal/ghapi"
)

// Token is the token the fake takes; any other is turned away with a 401.
const Token = "fakegh-token"

// Asset is one file of a release.
type Asset struct {
	Name   string
	Body   []byte
	Digest string
}

// Release is one release of a repo.
type Release struct {
	Tag        string
	Prerelease bool
	Assets     []Asset
}

// Server is the fake. Its fields may be set before and between requests.
type Server struct {
	*httptest.Server

	mu sync.Mutex
	// Releases are each repo's ("owner/repo"), newest first.
	Releases map[string][]Release
	// Latest is a repo's latest release tag where it is not its first stable one.
	Latest map[string]string
	// Tags are each repo's tags that have no release.
	Tags map[string][]string
	// Files are each repo's files at its root, by name.
	Files map[string]map[string][]byte
	// GraphQL answers a POST to /graphql with a status and a body.
	GraphQL func(query string) (int, string)
	// Fail, when it returns a status above zero, answers the request with that status and body first.
	Fail func(r *http.Request) (int, string)
	// FailHeaders are the headers a Fail answer carries.
	FailHeaders http.Header
	// Open answers a request with no token, as GitHub does a public repo's REST. GraphQL is never open.
	Open bool
	// Token is what an Enterprise host takes as its token; "" takes none.
	Token string
	// NotModified counts the requests answered 304.
	NotModified int
	calls       []string
	ids         map[int64]Asset
	idOf        map[string]int64

	host  string
	hosts map[string]*Server
	// Auth is every Authorization header the server was sent.
	Auth []string
}

// New starts a fake GitHub for this test and points gitbin at it, with its token in GH_TOKEN.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{Releases: map[string][]Release{}, Latest: map[string]string{}, Tags: map[string][]string{}, Files: map[string]map[string][]byte{}, ids: map[int64]Asset{}, idOf: map[string]int64{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	base, host, apiBase := ghapi.BaseURL, ghapi.APIHost, ghapi.APIBase
	ghapi.BaseURL = s.URL + "/"
	ghapi.APIHost = "127.0.0.1"
	ghapi.APIBase = func(h string) string {
		if h == ghapi.Host {
			return apiBase(h)
		}
		return s.URL + "/h/" + h + "/"
	}
	t.Cleanup(func() { ghapi.BaseURL, ghapi.APIHost, ghapi.APIBase = base, host, apiBase })
	t.Setenv("GH_TOKEN", Token)
	for _, name := range []string{"GH_HOST", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITLAB_TOKEN"} {
		t.Setenv(name, "")
	}
	return s
}

// Host is the GitHub Enterprise host with this name, served from the same server and kept apart.
func (s *Server) Host(name string) *Server {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.hosts[name]; ok {
		return h
	}
	h := &Server{Server: s.Server, host: name, Releases: map[string][]Release{}, Latest: map[string]string{}, Tags: map[string][]string{}, Files: map[string]map[string][]byte{}, ids: map[int64]Asset{}, idOf: map[string]int64{}}
	if s.hosts == nil {
		s.hosts = map[string]*Server{}
	}
	s.hosts[name] = h
	return h
}

// Calls are the requests made so far, as "METHOD /path".
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// AddRelease puts a release at the front of repo's, as the newest.
func (s *Server) AddRelease(repo string, r Release) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Releases[repo] = append([]Release{r}, s.Releases[repo]...)
}

// BlobSHA is the hash GitHub gives a file with this content.
func BlobSHA(data []byte) string {
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if rest, ok := strings.CutPrefix(r.URL.Path, "/h/"); ok {
		name, path, _ := strings.Cut(rest, "/")
		s.mu.Lock()
		h := s.hosts[name]
		s.mu.Unlock()
		if h == nil {
			notFound(w)
			return
		}
		r.URL.Path = "/" + path
		h.serve(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, r.Method+" "+r.URL.Path)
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
	want := Token
	if s.host != "" {
		want = s.Token
	}
	switch {
	case s.host != "" && want == "" && auth != "":
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "a token was sent to " + s.host})
		return
	case auth != "" && auth != "Bearer "+want:
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
		return
	case auth == "" && want != "" && !s.Open && s.host == "":
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
		return
	case auth == "" && r.Method == http.MethodPost && r.URL.Path == "/graphql":
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "This endpoint requires you to be authenticated."})
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/graphql":
		var body struct{ Query string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if s.GraphQL == nil {
			writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{}})
			return
		}
		code, out := s.GraphQL(body.Query)
		w.WriteHeader(code)
		_, _ = io.WriteString(w, out)
	case r.URL.Path == "/user":
		if auth == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Requires authentication"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"login": "tester"})
	case len(parts) >= 4 && parts[0] == "repos" && parts[3] == "contents":
		s.serveContents(w, r, parts[1]+"/"+parts[2], parts[4:])
	case len(parts) >= 4 && parts[0] == "repos" && parts[3] == "releases":
		s.serveReleases(w, r, parts[1]+"/"+parts[2], parts[4:])
	case len(parts) >= 6 && parts[0] == "repos" && parts[3] == "git" && parts[4] == "matching-refs" && parts[5] == "tags":
		s.serveMatchingTags(w, r, parts[1]+"/"+parts[2], strings.Join(parts[6:], "/"))
	default:
		notFound(w)
	}
}

func (s *Server) serveContents(w http.ResponseWriter, r *http.Request, repo string, rest []string) {
	files, ok := s.Files[repo]
	if !ok {
		notFound(w)
		return
	}
	if len(rest) == 0 {
		var list []map[string]string
		for name, data := range files {
			list = append(list, map[string]string{"path": name, "sha": BlobSHA(data)})
		}
		writeJSON(w, http.StatusOK, list)
		return
	}
	data, ok := files[strings.Join(rest, "/")]
	if !ok {
		notFound(w)
		return
	}
	_, _ = w.Write(data)
}

func (s *Server) serveMatchingTags(w http.ResponseWriter, r *http.Request, repo, prefix string) {
	prefix, _ = url.PathUnescape(prefix)
	if len(s.Releases[repo]) == 0 && len(s.Tags[repo]) == 0 {
		notFound(w)
		return
	}
	var names []string
	for _, rel := range s.Releases[repo] {
		names = append(names, rel.Tag)
	}
	names = append(names, s.Tags[repo]...)
	slices.Sort(names)
	names = slices.Compact(names)
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if perPage <= 0 {
		perPage = 30
	}
	if page <= 0 {
		page = 1
	}
	var matched []map[string]any
	for _, name := range names {
		if strings.HasPrefix(name, prefix) {
			matched = append(matched, map[string]any{"ref": "refs/tags/" + name, "object": map[string]string{"type": "commit"}})
		}
	}
	out := []map[string]any{}
	for i := (page - 1) * perPage; i < len(matched) && i < page*perPage; i++ {
		out = append(out, matched[i])
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) serveReleases(w http.ResponseWriter, r *http.Request, repo string, rest []string) {
	releases := s.Releases[repo]
	switch {
	case len(rest) == 1 && rest[0] == "latest":
		tag := s.Latest[repo]
		for i, rel := range releases {
			if (tag == "" && !rel.Prerelease) || rel.Tag == tag {
				s.writeTagged(w, r, s.render(repo, i, rel))
				return
			}
		}
		notFound(w)
	case len(rest) >= 2 && rest[0] == "tags":
		tag, _ := url.PathUnescape(strings.Join(rest[1:], "/"))
		for i, rel := range releases {
			if rel.Tag == tag {
				writeJSON(w, http.StatusOK, s.render(repo, i, rel))
				return
			}
		}
		notFound(w)
	case len(rest) == 2 && rest[0] == "assets":
		id, _ := strconv.ParseInt(rest[1], 10, 64)
		a, ok := s.ids[id]
		if !ok || r.Header.Get("Accept") != "application/octet-stream" {
			notFound(w)
			return
		}
		_, _ = w.Write(a.Body)
	default:
		notFound(w)
	}
}

func (s *Server) render(repo string, i int, rel Release) map[string]any {
	assets := make([]map[string]any, len(rel.Assets))
	for j, a := range rel.Assets {
		key := repo + "@" + rel.Tag + "/" + a.Name
		id, ok := s.idOf[key]
		if !ok {
			id = int64(len(s.idOf) + 1)
			s.idOf[key] = id
		}
		s.ids[id] = a
		assets[j] = map[string]any{
			"id": id, "name": a.Name, "size": len(a.Body), "digest": a.Digest,
			"browser_download_url": fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", repo, rel.Tag, a.Name),
		}
	}
	return map[string]any{"tag_name": rel.Tag, "prerelease": rel.Prerelease, "draft": false, "assets": assets}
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
	writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
}
