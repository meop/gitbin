// Package gh is the GitHub provider, for github.com and GitHub Enterprise hosts.
package gh

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/ghapi"
	"github.com/meop/gitbin/internal/provider"
)

type (
	Release     = provider.Release
	Asset       = provider.Asset
	BatchItem   = provider.BatchItem
	BatchResult = provider.BatchResult
)

var (
	ErrRateLimited = provider.ErrRateLimited
	ErrAuthFailed  = provider.ErrAuthFailed
)

// GitHub is the provider.Provider that asks GitHub's API. It is stateless: the host in each source says which API.
type GitHub struct{}

func New() *GitHub { return &GitHub{} }

func (*GitHub) GetLatestRelease(ctx context.Context, source string, spec provider.Spec) (Release, error) {
	return GetLatestRelease(ctx, source, spec)
}

func (*GitHub) GetReleaseByTag(ctx context.Context, source, tag string) (Release, error) {
	return GetReleaseByTag(ctx, source, tag)
}

func (*GitHub) FindLatestMatching(ctx context.Context, source string, c config.Constraint, spec provider.Spec) (Release, error) {
	return FindLatestMatching(ctx, source, c, spec)
}

func (*GitHub) DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error {
	return DownloadAsset(ctx, source, tag, pattern, dest)
}

// Checksums are the digests the API gives the assets themselves.
func (*GitHub) Checksums(_ context.Context, _ string, _ Release, assets []Asset) (map[string]string, error) {
	return provider.DigestChecksums(assets), nil
}

func (*GitHub) User(ctx context.Context, host, tok string) (string, error) {
	return ghapi.User(ctx, host, tok)
}

func (*GitHub) BatchLatestVersions(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult {
	return BatchLatestVersions(ctx, items, cacheTTL)
}

type repoRef struct{ host, owner, repo string }

// GitHub's projects are exactly owner/repo.
func parseSource(source string) (repoRef, error) {
	host, p, err := provider.SplitSource(source)
	if err != nil {
		return repoRef{}, err
	}
	owner, repo, _ := strings.Cut(p, "/")
	if strings.Contains(repo, "/") {
		return repoRef{}, fmt.Errorf("invalid source %q (a GitHub source is host/owner/repo)", source)
	}
	return repoRef{host: host, owner: owner, repo: repo}, nil
}

func (r repoRef) path(rest string) string {
	return fmt.Sprintf("repos/%s/%s/%s", r.owner, r.repo, rest)
}

func (r repoRef) getJSON(ctx context.Context, rest string, out any) error {
	return ghapi.GetJSONFor(ctx, r.host, r.path(rest), out)
}

// sanitizeRelease rejects the whole release for one unsafe asset name rather than dropping that asset.
func sanitizeRelease(rel Release) (Release, error) {
	for _, a := range rel.Assets {
		if !provider.ValidAssetName(a.Name) {
			return Release{}, fmt.Errorf("release %s: unsafe asset name %q", rel.TagName, a.Name)
		}
	}
	return rel, nil
}

const perPage = 100

// maxTagPages is as many tags as one prefix is expected to have
const maxTagPages = 10

type restRelease struct {
	TagName    string `json:"tag_name"`
	Prerelease bool   `json:"prerelease"`
	Draft      bool   `json:"draft"`
	Assets     []struct {
		ID                 int64  `json:"id"`
		Name               string `json:"name"`
		Size               int64  `json:"size"`
		Digest             string `json:"digest"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func fetchRelease(ctx context.Context, r repoRef, which string) (Release, error) {
	var rr restRelease
	if err := r.getJSON(ctx, "releases/"+which, &rr); err != nil {
		return Release{}, err
	}
	rel := Release{TagName: rr.TagName, IsPrerelease: rr.Prerelease}
	for _, a := range rr.Assets {
		rel.Assets = append(rel.Assets, Asset{ID: a.ID, Name: a.Name, Size: a.Size, URL: a.BrowserDownloadURL, Digest: a.Digest})
	}
	return sanitizeRelease(rel)
}

// a tag may have slashes ("@biomejs/biome@2.0.4"), which stay as they are
func escapeRef(ref string) string {
	segs := strings.Split(ref, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/")
}

type finder struct{ r repoRef }

func (f finder) Latest(ctx context.Context) (Release, error) { return fetchRelease(ctx, f.r, "latest") }

func (f finder) Release(ctx context.Context, tag string) (Release, error) {
	return viewRelease(ctx, f.r, tag)
}

func (f finder) Tags(ctx context.Context, prefix string) ([]string, error) {
	return matchingTags(ctx, f.r, prefix)
}

func matchingTags(ctx context.Context, r repoRef, prefix string) ([]string, error) {
	base := "git/matching-refs/tags"
	if prefix != "" {
		base += "/" + escapeRef(prefix)
	}
	var tags []string
	for page := 1; page <= maxTagPages; page++ {
		var got []struct {
			Ref string `json:"ref"`
		}
		if err := r.getJSON(ctx, fmt.Sprintf("%s?per_page=%d&page=%d", base, perPage, page), &got); err != nil {
			return nil, err
		}
		for _, g := range got {
			tags = append(tags, strings.TrimPrefix(g.Ref, "refs/tags/"))
		}
		if len(got) < perPage {
			break
		}
	}
	return tags, nil
}

// GetLatestRelease is the latest release when its tag fits the spec's template, else the newest template tag with a
// release.
func GetLatestRelease(ctx context.Context, source string, spec provider.Spec) (Release, error) {
	r, err := parseSource(source)
	if err != nil {
		return Release{}, err
	}
	return provider.Latest(ctx, source, spec, finder{r})
}

// GetReleaseByTag fetches the release of a tag, as given.
func GetReleaseByTag(ctx context.Context, source, tag string) (Release, error) {
	r, err := parseSource(source)
	if err != nil {
		return Release{}, err
	}
	return viewRelease(ctx, r, tag)
}

// FindLatestMatching fetches the newest stable release in c's line, among the spec's template's tags.
func FindLatestMatching(ctx context.Context, source string, c config.Constraint, spec provider.Spec) (Release, error) {
	r, err := parseSource(source)
	if err != nil {
		return Release{}, err
	}
	return provider.Matching(ctx, source, spec, c, finder{r})
}

// DownloadAsset writes every asset of tag's release matching the glob pattern into dest, replacing by rename. A pattern
// no asset matches is an error.
func DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error {
	r, err := parseSource(source)
	if err != nil {
		return err
	}
	return downloadAsset(ctx, r, tag, pattern, dest)
}

func downloadAsset(ctx context.Context, r repoRef, tag, pattern, dest string) error {
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	rel, err := viewRelease(ctx, r, tag)
	if err != nil {
		return err
	}
	matched := provider.MatchAssets(rel.Assets, pattern)
	for _, a := range matched {
		if err := downloadTo(ctx, r.host, r.path(fmt.Sprintf("releases/assets/%d", a.ID)), filepath.Join(dest, a.Name)); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
	}
	if len(matched) == 0 {
		return fmt.Errorf("release %s: no asset matches %q", tag, pattern)
	}
	return nil
}

func downloadTo(ctx context.Context, host, apiPath, file string) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := ghapi.DownloadFor(ctx, host, apiPath, tmp); err != nil {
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

func viewRelease(ctx context.Context, r repoRef, tag string) (Release, error) {
	return fetchRelease(ctx, r, "tags/"+escapeRef(tag))
}
