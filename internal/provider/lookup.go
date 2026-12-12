package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/meop/golie/vers"

	"github.com/meop/gitbin/internal/config"
)

const maxCandidates = 10

// Finder is the three requests a host answers that Latest and Matching are made of.
type Finder interface {
	// Latest is the host's own latest release: its newest stable one.
	Latest(ctx context.Context) (Release, error)
	// Tags are the project's tags that start with prefix, in no order.
	Tags(ctx context.Context, prefix string) ([]string, error)
	// Release is the release of a tag.
	Release(ctx context.Context, tag string) (Release, error)
}

// Latest is source's newest stable release: the host's latest when its tag fits the spec, else the newest stable tag
// of the template that has a release (a project with several products). The default spec tries "v{version}" tags
// before bare ones.
func Latest(ctx context.Context, source string, spec Spec, f Finder) (Release, error) {
	rel, err := f.Latest(ctx)
	if err != nil {
		return Release{}, err
	}
	if installable(rel, spec) {
		return rel, nil
	}
	got, err := releaseInLine(ctx, f, spec, config.Constraint{})
	if err != nil {
		return Release{}, err
	}
	if got == nil {
		return Release{}, noneFound(source, spec, rel.TagName)
	}
	return *got, nil
}

// Matching is the newest stable release of source in c's line.
func Matching(ctx context.Context, source string, spec Spec, c config.Constraint, f Finder) (Release, error) {
	got, err := releaseInLine(ctx, f, spec, c)
	if err != nil {
		return Release{}, err
	}
	if got == nil {
		return Release{}, fmt.Errorf("%s: %w matching %q", source, ErrNoMatch, c.Raw)
	}
	return *got, nil
}

func releaseInLine(ctx context.Context, f Finder, spec Spec, c config.Constraint) (*Release, error) {
	for _, form := range spec.Forms() {
		tags, err := f.Tags(ctx, LinePrefix(form.Tag, c))
		if err != nil {
			return nil, err
		}
		got, err := firstRelease(ctx, f, Newest(tags, form, c))
		if err != nil || got != nil {
			return got, err
		}
	}
	return nil, nil
}

// NewestTag is the newest stable tag fitting the spec, and in c's line when it has one.
func NewestTag(tags []string, spec Spec, c config.Constraint) (string, bool) {
	if got := Newest(tags, spec, c); len(got) > 0 {
		return got[0], true
	}
	return "", false
}

// TagInLine is the newest stable tag in c's line, any for a zero Constraint, asked of f without reading a release.
func TagInLine(ctx context.Context, f Finder, spec Spec, c config.Constraint) (tag string, ok bool, err error) {
	for _, form := range spec.Forms() {
		tags, err := f.Tags(ctx, LinePrefix(form.Tag, c))
		if err != nil {
			return "", false, err
		}
		if tag, ok := NewestTag(tags, form, c); ok {
			return tag, true, nil
		}
	}
	return "", false, nil
}

// LatestTag is source's newest stable tag by the same rule as Latest.
func LatestTag(ctx context.Context, source string, spec Spec, f Finder) (string, error) {
	rel, err := f.Latest(ctx)
	if err != nil {
		return "", err
	}
	if installable(rel, spec) {
		return rel.TagName, nil
	}
	return LatestTagByTags(ctx, source, spec, f, rel.TagName)
}

// LatestTagByTags is the newest stable tag fitting the spec by a tag query, for when the host's latest does not fit.
func LatestTagByTags(ctx context.Context, source string, spec Spec, f Finder, latest string) (string, error) {
	tag, ok, err := TagInLine(ctx, f, spec, config.Constraint{})
	if err != nil {
		return "", err
	}
	if !ok {
		return "", noneFound(source, spec, latest)
	}
	return tag, nil
}

// PinnedTag is the newest stable tag in c's line, by a tag query.
func PinnedTag(ctx context.Context, source string, spec Spec, c config.Constraint, f Finder) (string, error) {
	tag, ok, err := TagInLine(ctx, f, spec, c)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%s: %w matching %q", source, ErrNoMatch, c.Raw)
	}
	return tag, nil
}

// LinePrefix is the start of template t's tags in c's line. There is no dot after the last number, so "v14" itself is
// found; "v140.0.0" and "v14.10.0" are for Newest to leave out.
func LinePrefix(t config.TagTemplate, c config.Constraint) string {
	switch {
	case c.Raw == "":
		return t.Prefix()
	case c.Level == config.PinMinor:
		return fmt.Sprintf("%s%d.%d", t.Prefix(), c.Major, c.Minor)
	}
	return fmt.Sprintf("%s%d", t.Prefix(), c.Major)
}

// Newest are the stable tags fitting the spec, newest first (an earlier form first on a tie), in c's line unless c is
// zero.
func Newest(tags []string, spec Spec, c config.Constraint) []string {
	type cand struct {
		tag, ver string
		form     int
	}
	var cands []cand
	seen := map[string]bool{}
	for _, tag := range tags {
		ver, form, ok := spec.Match(tag)
		if !ok || seen[tag] || config.IsPrerelease(ver) || c.Raw != "" && !config.Matches(c, ver) {
			continue
		}
		seen[tag] = true
		cands = append(cands, cand{tag, ver, form})
	}
	slices.SortStableFunc(cands, func(a, b cand) int {
		if d := config.CompareVersions(b.ver, a.ver); d != 0 {
			return d
		}
		return a.form - b.form
	})
	out := make([]string, len(cands))
	for i, cd := range cands {
		out[i] = cd.tag
	}
	return out
}

func installable(rel Release, spec Spec) bool {
	return !rel.IsPrerelease && Usable(rel.TagName, spec)
}

// Usable says whether tag fits the spec's templates and names no prerelease.
func Usable(tag string, spec Spec) bool {
	ver, _, ok := spec.Match(tag)
	return ok && !config.IsPrerelease(ver)
}

// Only the first maxCandidates are tried. A tag with no release is passed over; any other failure stops.
func firstRelease(ctx context.Context, f Finder, tags []string) (*Release, error) {
	for _, tag := range tags[:min(len(tags), maxCandidates)] {
		rel, err := f.Release(ctx, tag)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, err
		}
		if rel.IsPrerelease {
			continue
		}
		return &rel, nil
	}
	return nil, nil
}

// latest fitting the template means only prereleases; otherwise the project tags its releases some other way
func noneFound(source string, spec Spec, latest string) error {
	if _, _, ok := spec.Match(latest); ok {
		return fmt.Errorf("%s: %w: only prereleases", source, ErrNoMatch)
	}
	return NoTagMatch(source, spec, latest)
}

// NoTagMatch is the error for a project whose releases are not tagged as the spec says; it suggests the registry entry
// that would fit latest.
func NoTagMatch(source string, spec Spec, latest string) error {
	msg := fmt.Sprintf("%s: no release tag matches %s", source, spec.Describe())
	if latest != "" {
		msg += fmt.Sprintf(" (latest is %q)", latest)
	}
	if lead, _, _, ok := vers.SplitJunk(latest); ok {
		msg += fmt.Sprintf("; add a registry entry with tag = %q", lead+config.VersionPlaceholder)
	} else {
		msg += "; add a registry entry with a tag template"
	}
	return errors.New(strings.TrimSpace(msg))
}
