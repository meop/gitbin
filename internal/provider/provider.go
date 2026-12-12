// Package provider is what gitbin asks of a release host, GitHub or GitLab.
//
// Everything here speaks in full sources, a host and a project path with no scheme ("gitlab.com/group/subgroup/project"),
// so a caller never splits one into an owner and a repo.
package provider

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/httpc"
)

// Provider names, as the manifest's and the registry's host tables spell them.
const (
	GitHub = "github"
	GitLab = "gitlab"
)

var (
	ErrRateLimited = httpc.ErrRateLimited
	ErrAuthFailed  = httpc.ErrAuthFailed
	ErrNotFound    = httpc.ErrNotFound
	// ErrNoMatch is a project that exists but has no release the request asks for.
	ErrNoMatch = errors.New("no release found")
)

// IsRateLimited reports whether err is a host turning requests away for their number.
func IsRateLimited(err error) bool {
	return errors.Is(err, ErrRateLimited) || err != nil && strings.Contains(strings.ToLower(err.Error()), "rate limit")
}

// Absent reports whether err says a project, or a release of it, is not there, as against a host failing to answer.
func Absent(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, ErrNoMatch)
}

// Provider is one kind of release host. Every method takes the full source.
//
// A release a provider gives has no pointer hop made: ReleaseFor and ReleaseAt do that.
type Provider interface {
	GetLatestRelease(ctx context.Context, source string, spec Spec) (Release, error)
	GetReleaseByTag(ctx context.Context, source, tag string) (Release, error)
	FindLatestMatching(ctx context.Context, source string, c config.Constraint, spec Spec) (Release, error)
	DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error
	BatchLatestVersions(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult
	// Checksums is the lowercase hex SHA256 the host publishes for each of assets, by asset name. An asset with none is
	// left out, and stays installable.
	Checksums(ctx context.Context, source string, rel Release, assets []Asset) (map[string]string, error)
	// User is the login tok belongs to on host.
	User(ctx context.Context, host, tok string) (string, error)
}

type Asset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"url"`
	Digest string `json:"digest"`
}

type Release struct {
	TagName      string  `json:"tagName"`
	IsPrerelease bool    `json:"isPrerelease"`
	Assets       []Asset `json:"assets"`
	// AssetTag is the tag the assets are attached to, set only after a pointer hop.
	AssetTag string `json:"-"`
}

// DownloadTag is the tag to fetch this release's assets from.
func (r Release) DownloadTag() string {
	if r.AssetTag != "" {
		return r.AssetTag
	}
	return r.TagName
}

// BatchItem is one install to check for a newer release.
type BatchItem struct {
	Key    string
	Source string
	Pin    config.Constraint
	Spec   Spec
}

// BatchResult is the answer for the BatchItem with the same Key.
type BatchResult struct {
	Key       string
	LatestTag string
	Err       error
}

// SplitSource is the host and the project path of a source. The path has at least two non-empty components: GitHub's
// are exactly owner/repo, GitLab's may nest groups.
func SplitSource(source string) (host, path string, err error) {
	host, path, ok := strings.Cut(source, "/")
	if !ok || host == "" || !validPath(path) {
		return "", "", fmt.Errorf("invalid source %q (want host/path, as in github.com/owner/repo)", source)
	}
	return host, path, nil
}

func validPath(path string) bool {
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return false
	}
	return !slices.Contains(parts, "")
}

// ValidAssetName reports whether name is a plain filename. A host's API gives no such guarantee.
func ValidAssetName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return filepath.Base(name) == name && !strings.ContainsAny(name, `/\`)
}

// MatchAssets are the assets a download's pattern names: the one named exactly, else those the glob matches.
func MatchAssets(assets []Asset, pattern string) []Asset {
	for _, a := range assets {
		if a.Name == pattern {
			return []Asset{a}
		}
	}
	var out []Asset
	for _, a := range assets {
		if ok, _ := path.Match(pattern, a.Name); ok {
			out = append(out, a)
		}
	}
	return out
}

// Spec is what the registry says of a package's tags and pointer.
type Spec = config.Spec

// ReleaseFor is the release ver asks of source: the latest for none, the tag the spec makes of an exact version, and
// the newest in its line for a major or minor pin, with any pointer followed.
func ReleaseFor(ctx context.Context, p Provider, source, ver string, spec Spec) (Release, error) {
	rel, err := releaseFor(ctx, p, source, ver, spec)
	if err != nil {
		return Release{}, err
	}
	return ResolvePointer(ctx, p, source, rel, spec)
}

// ReleaseAt is the release of a tag as given, with the pointer followed.
func ReleaseAt(ctx context.Context, p Provider, source, tag string, spec Spec) (Release, error) {
	rel, err := p.GetReleaseByTag(ctx, source, tag)
	if err != nil {
		return Release{}, err
	}
	return ResolvePointer(ctx, p, source, rel, spec)
}

func releaseFor(ctx context.Context, p Provider, source, ver string, spec Spec) (Release, error) {
	if ver == "" {
		return p.GetLatestRelease(ctx, source, spec)
	}
	c, err := config.ParseConstraint(ver)
	if err != nil {
		return Release{}, err
	}
	if c.Level == config.PinExact {
		return exactRelease(ctx, p, source, c.Raw, spec)
	}
	return p.FindLatestMatching(ctx, source, c, spec)
}

// the first form with a release wins: "v1.2.3", then for the default "1.2.3"
func exactRelease(ctx context.Context, p Provider, source, ver string, spec Spec) (Release, error) {
	var first error
	for _, form := range spec.Forms() {
		rel, err := p.GetReleaseByTag(ctx, source, form.Tag.Format(ver))
		if err == nil {
			return rel, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return Release{}, err
		}
		if first == nil {
			first = err
		}
	}
	return Release{}, first
}
