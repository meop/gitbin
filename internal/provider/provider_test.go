package provider_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/provider"
)

func TestSplitSource(t *testing.T) {
	cases := []struct {
		source    string
		host      string
		path      string
		wantError bool
	}{
		{"github.com/sharkdp/bat", "github.com", "sharkdp/bat", false},
		{"ghe.example.com/myorg/mytool", "ghe.example.com", "myorg/mytool", false},
		// GitLab groups nest
		{"gitlab.com/group/subgroup/project", "gitlab.com", "group/subgroup/project", false},
		// a project's name can have dots, as can a group's
		{"github.com/vercel/next.js", "github.com", "vercel/next.js", false},
		{"gitlab.gnome.org/GNOME/gtk.docs/project", "gitlab.gnome.org", "GNOME/gtk.docs/project", false},
		{"github.com/", "", "", true},
		{"github.com/onlyone", "", "", true},
		{"notasource", "", "", true},
		{"/a/b", "", "", true},
		{"github.com/a//b", "", "", true},
		{"github.com/a/b/", "", "", true},
	}
	for _, c := range cases {
		host, path, err := provider.SplitSource(c.source)
		if c.wantError != (err != nil) || host != c.host || path != c.path {
			t.Errorf("SplitSource(%q) = %q, %q, %v; want %q, %q, error %v", c.source, host, path, err, c.host, c.path, c.wantError)
		}
	}
}

func TestIsRateLimited(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{provider.ErrRateLimited, true},
		{fmt.Errorf("wrapped: %w", provider.ErrRateLimited), true},
		{errors.New("API rate limit exceeded for user"), true},
		{errors.New("HTTP 502: bad gateway"), false},
	}
	for _, c := range cases {
		if got := provider.IsRateLimited(c.err); got != c.want {
			t.Errorf("IsRateLimited(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

func TestAbsent(t *testing.T) {
	if !provider.Absent(fmt.Errorf("x: %w", provider.ErrNotFound)) || !provider.Absent(fmt.Errorf("%w matching 2", provider.ErrNoMatch)) {
		t.Error("a missing project, or a release no pin matches, is absent")
	}
	if provider.Absent(provider.ErrRateLimited) || provider.Absent(errors.New("HTTP 500")) || provider.Absent(nil) {
		t.Error("a host that failed to answer has not said the project is absent")
	}
}

// releaseForProvider tags each release for the lookup that made it.
type releaseForProvider struct {
	stubProvider
	matched config.Constraint
}

func (c *releaseForProvider) GetLatestRelease(context.Context, string, provider.Spec) (provider.Release, error) {
	return provider.Release{TagName: "latest"}, nil
}

func (c *releaseForProvider) GetReleaseByTag(_ context.Context, _, tag string) (provider.Release, error) {
	return provider.Release{TagName: "tag " + tag}, nil
}

func (c *releaseForProvider) FindLatestMatching(_ context.Context, _ string, con config.Constraint, _ provider.Spec) (provider.Release, error) {
	c.matched = con
	return provider.Release{TagName: "matching"}, nil
}

func TestReleaseFor(t *testing.T) {
	cases := []struct {
		ver   string
		spec  string
		want  string
		level config.PinLevel
	}{
		{ver: "", want: "latest"},
		{ver: "2", want: "matching", level: config.PinMajor},
		{ver: "2.2", want: "matching", level: config.PinMinor},
		{ver: "v2", want: "matching", level: config.PinMajor},
		{ver: "2.2.6", want: "tag v2.2.6"},
		{ver: "v2.2.6", want: "tag v2.2.6"},
		{ver: "2.2.6", spec: "{version}", want: "tag 2.2.6"},
		{ver: "2.2.6", spec: "rust-v{version}", want: "tag rust-v2.2.6"},
		{ver: "v2.2.6", spec: "@biomejs/biome@{version}", want: "tag @biomejs/biome@2.2.6"},
	}
	for _, tc := range cases {
		t.Run(tc.ver+tc.spec, func(t *testing.T) {
			p := &releaseForProvider{}
			rel, err := provider.ReleaseFor(context.Background(), p, "github.com/o/r", tc.ver, provider.Spec{Tag: config.TagTemplate(tc.spec)})
			if err != nil {
				t.Fatalf("ReleaseFor(%q): %v", tc.ver, err)
			}
			if rel.TagName != tc.want {
				t.Errorf("ReleaseFor(%q) = %q, want %q", tc.ver, rel.TagName, tc.want)
			}
			if tc.want == "matching" && p.matched.Level != tc.level {
				t.Errorf("ReleaseFor(%q) matched at level %v, want %v", tc.ver, p.matched.Level, tc.level)
			}
		})
	}
}

func TestReleaseFor_BadVersion(t *testing.T) {
	if _, err := provider.ReleaseFor(context.Background(), &releaseForProvider{}, "github.com/o/r", "not-a-version", provider.Spec{}); err == nil {
		t.Error("expected an error for a version that is not one")
	}
}

// bareOnlyProvider has only the bare form of each tag
type bareOnlyProvider struct {
	releaseForProvider
	asked []string
}

func (b *bareOnlyProvider) GetReleaseByTag(_ context.Context, _, tag string) (provider.Release, error) {
	b.asked = append(b.asked, tag)
	if strings.HasPrefix(tag, "v") {
		return provider.Release{}, fmt.Errorf("%w: %s", provider.ErrNotFound, tag)
	}
	return provider.Release{TagName: "tag " + tag}, nil
}

func TestReleaseFor_ExactPinFallsBackToTheBareTag(t *testing.T) {
	p := &bareOnlyProvider{}
	rel, err := provider.ReleaseFor(context.Background(), p, "github.com/o/r", "2.2.6", provider.Spec{})
	if err != nil || rel.TagName != "tag 2.2.6" || fmt.Sprint(p.asked) != "[v2.2.6 2.2.6]" {
		t.Errorf("%+v, %v, %v", rel, err, p.asked)
	}
	p = &bareOnlyProvider{}
	if _, err := provider.ReleaseFor(context.Background(), p, "github.com/o/r", "2.2.6", provider.Spec{Tag: "v{version}"}); !errors.Is(err, provider.ErrNotFound) || len(p.asked) != 1 {
		t.Errorf("an explicit template is the only one asked: %v, %v", err, p.asked)
	}
}
