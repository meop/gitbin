// Package gitlab is the GitLab provider, for gitlab.com and self-managed instances. A release's assets are its links,
// which have no size or digest.
package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	neturl "net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/httpc"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/gitbin/internal/token"
)

// APIBase is the base URL of a GitLab host's REST API, a var so a test can redirect it.
var APIBase = func(host string) string { return "https://" + host + "/api/v4/" }

// GitLab is the provider.Provider that asks GitLab's API. It is stateless: the host in each source says which API.
type GitLab struct{}

func New() *GitLab { return &GitLab{} }

const (
	pageSize = 100
	// maxTagPages is as many tags as one prefix is expected to have
	maxTagPages     = 10
	workers         = 5
	maxChecksumFile = 4 << 20
)

// Token is the token gitbin uses for a GitLab host, and where it came from.
func Token(host string) (string, token.Source) { return token.Lookup(host, token.GitLab) }

type session struct {
	host string
	tok  string
	api  *gl.Client
	http *http.Client
}

var (
	sessionsMu sync.Mutex
	sessions   = map[[4]string]*session{}
)

func sessionFor(host, tok string) (*session, error) {
	base := APIBase(host)
	u, err := neturl.Parse(base)
	if err != nil {
		return nil, err
	}
	cacheDir, err := store.HTTPCacheDir()
	if err != nil {
		return nil, err
	}
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	key := [4]string{host, base, tok, cacheDir}
	if s, ok := sessions[key]; ok {
		return s, nil
	}
	hc := &http.Client{
		Transport: httpc.NewTransport(httpc.Options{
			Host: host, Authority: u.Host, Token: tok, CacheDir: cacheDir, Base: http.DefaultTransport,
		}),
		CheckRedirect: httpc.CheckRedirect,
	}
	// the transport sends the token and answers rate limits, so the client neither carries a token nor retries
	api, err := gl.NewAuthSourceClient(gl.Unauthenticated{},
		gl.WithBaseURL(base), gl.WithHTTPClient(hc), gl.WithoutRetries(), gl.WithUserAgent("gitbin"))
	if err != nil {
		return nil, err
	}
	s := &session{host: host, tok: tok, api: api, http: hc}
	sessions[key] = s
	return s, nil
}

func parse(source string) (*session, string, error) {
	host, p, err := provider.SplitSource(source)
	if err != nil {
		return nil, "", err
	}
	tok, _ := Token(host)
	s, err := sessionFor(host, tok)
	return s, p, err
}

func (s *session) fail(err error) error {
	if rl, ok := errors.AsType[*httpc.RateLimitError](err); ok {
		return rl
	}
	if errors.Is(err, gl.ErrNotFound) {
		return fmt.Errorf("%w: HTTP 404 on %s", httpc.ErrNotFound, s.host)
	}
	var er *gl.ErrorResponse
	if errors.As(err, &er) && er.Response != nil {
		msg := er.Message
		if msg == "" {
			msg = strings.TrimSpace(string(er.Body))
		}
		err = httpc.StatusError(s.host, s.tok != "", er.Response.StatusCode, er.Response.Header, er.Response.Request.URL.Path, msg)
		if s.tok != "" && errors.Is(err, httpc.ErrAuthFailed) {
			err = fmt.Errorf("%w; check the token, or run `gitbin auth login %s` for a new one", err, s.host)
		}
	}
	return err
}

// A link is named for its name when that is a filename, else for the last part of its URL; one with neither, a repeat
// of an earlier name, or an image is left out.
func release(r *gl.Release) provider.Release {
	rel := provider.Release{TagName: r.TagName, IsPrerelease: config.IsPrerelease(r.TagName)}
	seen := map[string]bool{}
	for _, l := range r.Assets.Links {
		if l == nil || l.LinkType == gl.ImageLinkType {
			continue
		}
		u := l.DirectAssetURL
		if u == "" {
			u = l.URL
		}
		name := l.Name
		if fromURL := nameFromURL(u); !provider.ValidAssetName(name) || path.Ext(name) == "" && knownExt(fromURL) {
			name = fromURL
		}
		if u == "" || !provider.ValidAssetName(name) || seen[name] {
			continue
		}
		seen[name] = true
		rel.Assets = append(rel.Assets, provider.Asset{Name: name, URL: u})
	}
	return rel
}

// fileExts make a URL's last part a file name where a link's own name is a title. A version's ".0" is not one.
var fileExts = []string{
	".tar.gz", ".tgz", ".tar.xz", ".txz", ".tar.zst", ".tzst", ".tar.bz2", ".tbz2", ".tar", ".gz", ".xz", ".zst", ".bz2",
	".zip", ".7z", ".exe", ".msi", ".deb", ".rpm", ".apk", ".appimage", ".dmg", ".pkg", ".txt",
}

func knownExt(name string) bool {
	lower := strings.ToLower(name)
	return slices.ContainsFunc(fileExts, func(e string) bool { return strings.HasSuffix(lower, e) })
}

func nameFromURL(u string) string {
	pu, err := neturl.Parse(u)
	if err != nil {
		return ""
	}
	return path.Base(pu.Path)
}

// An upcoming release, dated in the future, is a prerelease.
type finder struct {
	s *session
	p string
}

func (f finder) Latest(ctx context.Context) (provider.Release, error) {
	r, _, err := f.s.api.Releases.GetLatestRelease(f.p, gl.WithContext(ctx))
	if err != nil {
		return provider.Release{}, f.s.fail(err)
	}
	return installable(r), nil
}

func (f finder) Release(ctx context.Context, tag string) (provider.Release, error) {
	r, _, err := f.s.api.Releases.GetRelease(f.p, tag, gl.WithContext(ctx))
	if err != nil {
		return provider.Release{}, f.s.fail(err)
	}
	return installable(r), nil
}

// the tag search takes ^ for the start
func (f finder) Tags(ctx context.Context, prefix string) ([]string, error) {
	var tags []string
	for page := int64(1); page <= maxTagPages; page++ {
		got, resp, err := f.s.api.Tags.ListTags(f.p, &gl.ListTagsOptions{
			Page:    page,
			PerPage: pageSize,
			Search:  new("^" + prefix),
		}, gl.WithContext(ctx))
		if err != nil {
			return nil, f.s.fail(err)
		}
		for _, t := range got {
			tags = append(tags, t.Name)
		}
		if resp.NextPage == 0 || len(got) == 0 {
			break
		}
	}
	return tags, nil
}

func installable(r *gl.Release) provider.Release {
	rel := release(r)
	if r.UpcomingRelease {
		rel.IsPrerelease = true
	}
	return rel
}

// GetLatestRelease is the latest release when its tag fits the spec's template, else the newest template tag with a
// release.
func (*GitLab) GetLatestRelease(ctx context.Context, source string, spec provider.Spec) (provider.Release, error) {
	s, p, err := parse(source)
	if err != nil {
		return provider.Release{}, err
	}
	return provider.Latest(ctx, source, spec, finder{s, p})
}

// GetReleaseByTag fetches the release of a tag, as given.
func (*GitLab) GetReleaseByTag(ctx context.Context, source, tag string) (provider.Release, error) {
	s, p, err := parse(source)
	if err != nil {
		return provider.Release{}, err
	}
	return s.byTag(ctx, p, tag)
}

func (s *session) byTag(ctx context.Context, p, tag string) (provider.Release, error) {
	r, _, err := s.api.Releases.GetRelease(p, tag, gl.WithContext(ctx))
	if err != nil {
		return provider.Release{}, s.fail(err)
	}
	return release(r), nil
}

// FindLatestMatching fetches the newest stable release in c's line, among the spec's template's tags.
func (*GitLab) FindLatestMatching(ctx context.Context, source string, c config.Constraint, spec provider.Spec) (provider.Release, error) {
	s, p, err := parse(source)
	if err != nil {
		return provider.Release{}, err
	}
	return provider.Matching(ctx, source, spec, c, finder{s, p})
}

// DownloadAsset writes every asset of tag's release matching the glob pattern into dest, replacing by rename. A pattern
// no asset matches is an error.
func (*GitLab) DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error {
	s, p, err := parse(source)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	rel, err := s.byTag(ctx, p, tag)
	if err != nil {
		return err
	}
	matched := provider.MatchAssets(rel.Assets, pattern)
	for _, a := range matched {
		if err := s.downloadTo(ctx, a.URL, filepath.Join(dest, a.Name)); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
	}
	if len(matched) == 0 {
		return fmt.Errorf("release %s: no asset matches %q", tag, pattern)
	}
	return nil
}

func (s *session) get(ctx context.Context, u, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "gitbin")
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, s.fail(err)
	}
	if resp.StatusCode < 300 {
		if accept == "application/octet-stream" && notAFile(resp) {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("%s answered with a web page, not the file (%s): the link may need a token that can see it, so try `gitbin auth login %s`, or the release's permissions hide it",
				u, resp.Request.URL.Path, s.host)
		}
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return nil, s.fail(&gl.ErrorResponse{Body: data, Response: resp, Message: strings.TrimSpace(string(data))})
}

// a link to a private file lands on GitLab's sign-in page when there is no access
func notAFile(resp *http.Response) bool {
	if strings.Contains(resp.Request.URL.Path, "/users/sign_in") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))), "text/html")
}

func (s *session) downloadTo(ctx context.Context, u, file string) error {
	resp, err := s.get(ctx, u, "application/octet-stream")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// CreateTemp makes it its owner's alone; a download is anyone's to read
	if err := os.Chmod(tmp.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// Checksums gives the hash the release's checksum lists (checksums.txt, SHA256SUMS) have for each of assets. A release
// with no list gives none.
func (*GitLab) Checksums(ctx context.Context, source string, rel provider.Release, assets []provider.Asset) (map[string]string, error) {
	s, _, err := parse(source)
	if err != nil {
		return nil, err
	}
	sums := map[string]string{}
	for _, a := range rel.Assets {
		if !provider.IsChecksumFile(a.Name) {
			continue
		}
		list, err := s.checksumList(ctx, a.URL)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.Name, err)
		}
		maps.Copy(sums, list)
	}
	out := map[string]string{}
	for _, a := range assets {
		if sum, ok := sums[a.Name]; ok {
			out[a.Name] = sum
			continue
		}
		for name, sum := range sums {
			if path.Base(name) == a.Name {
				out[a.Name] = sum
			}
		}
	}
	return out, nil
}

func (s *session) checksumList(ctx context.Context, u string) (map[string]string, error) {
	resp, err := s.get(ctx, u, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return provider.ParseChecksums(io.LimitReader(resp.Body, maxChecksumFile))
}

// User is the login tok belongs to on host.
func (*GitLab) User(ctx context.Context, host, tok string) (string, error) {
	s, err := sessionFor(host, tok)
	if err != nil {
		return "", err
	}
	resp, err := s.get(ctx, APIBase(host)+"user", "application/json")
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var u struct {
		Username string `json:"username"`
	}
	if err := decode(resp.Body, &u); err != nil {
		return "", fmt.Errorf("reading user: %w", err)
	}
	return u.Username, nil
}

// BatchLatestVersions finds each item's latest tag, or for a pinned install the newest its pin matches. Answers
// younger than cacheTTL are used without asking.
func (*GitLab) BatchLatestVersions(ctx context.Context, items []provider.BatchItem, cacheTTL string) []provider.BatchResult {
	if ttl, err := time.ParseDuration(cacheTTL); err == nil && ttl > 0 {
		ctx = httpc.WithTTL(ctx, ttl)
	}
	tasks := make([]parallel.Task[provider.BatchResult], len(items))
	for i, item := range items {
		tasks[i] = parallel.Task[provider.BatchResult]{
			Name: item.Key,
			Run:  func() (provider.BatchResult, error) { return latest(ctx, item), nil },
		}
	}
	results := make([]provider.BatchResult, len(items))
	for i, res := range parallel.Run(ctx, tasks, workers) {
		results[i] = res.Value
		if res.Err != nil {
			results[i] = provider.BatchResult{Key: items[i].Key, Err: res.Err}
		}
	}
	return results
}

func latest(ctx context.Context, item provider.BatchItem) provider.BatchResult {
	s, p, err := parse(item.Source)
	if err != nil {
		return provider.BatchResult{Key: item.Key, Err: err}
	}
	f := finder{s, p}
	if item.Pin.Raw == "" {
		tag, err := provider.LatestTag(ctx, item.Source, item.Spec, f)
		return provider.BatchResult{Key: item.Key, LatestTag: tag, Err: err}
	}
	tag, err := provider.PinnedTag(ctx, item.Source, item.Spec, item.Pin, f)
	return provider.BatchResult{Key: item.Key, LatestTag: tag, Err: err}
}

func decode(r io.Reader, out any) error { return json.NewDecoder(r).Decode(out) }
