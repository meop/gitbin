package provider_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/meop/golie/manifest"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/provider"
)

// stubProvider answers nothing; a test embeds it and overrides what it asks.
type stubProvider struct{}

func (stubProvider) GetLatestRelease(context.Context, string, provider.Spec) (provider.Release, error) {
	return provider.Release{}, fmt.Errorf("unexpected")
}

func (stubProvider) GetReleaseByTag(context.Context, string, string) (provider.Release, error) {
	return provider.Release{}, fmt.Errorf("unexpected")
}

func (stubProvider) FindLatestMatching(context.Context, string, config.Constraint, provider.Spec) (provider.Release, error) {
	return provider.Release{}, fmt.Errorf("unexpected")
}

func (stubProvider) DownloadAsset(context.Context, string, string, string, string) error {
	return fmt.Errorf("unexpected")
}

func (stubProvider) Checksums(context.Context, string, provider.Release, []provider.Asset) (map[string]string, error) {
	return nil, fmt.Errorf("unexpected")
}

func (stubProvider) User(context.Context, string, string) (string, error) {
	return "", fmt.Errorf("unexpected")
}

func (stubProvider) BatchLatestVersions(_ context.Context, items []provider.BatchItem, _ string) []provider.BatchResult {
	out := make([]provider.BatchResult, len(items))
	for i, it := range items {
		out[i] = provider.BatchResult{Key: it.Key, Err: fmt.Errorf("unexpected")}
	}
	return out
}

// named answers every lookup with its own name as the tag.
type named struct {
	stubProvider
	name string
	mu   sync.Mutex
	seen []string
}

func (n *named) GetLatestRelease(_ context.Context, source string, _ provider.Spec) (provider.Release, error) {
	n.mu.Lock()
	n.seen = append(n.seen, source)
	n.mu.Unlock()
	return provider.Release{TagName: n.name}, nil
}

func (n *named) BatchLatestVersions(_ context.Context, items []provider.BatchItem, _ string) []provider.BatchResult {
	out := make([]provider.BatchResult, len(items))
	for i, it := range items {
		out[i] = provider.BatchResult{Key: it.Key, LatestTag: n.name + ":" + it.Source}
	}
	return out
}

func newRouter(hosts *provider.Hosts) (*provider.Router, *named, *named) {
	gh, gl := &named{name: "github"}, &named{name: "gitlab"}
	return provider.NewRouter(hosts, map[string]provider.Provider{provider.GitHub: gh, provider.GitLab: gl}), gh, gl
}

func installProbe(t *testing.T, p *fakegh.Probe) {
	t.Helper()
	old := provider.ProbeClient
	provider.ProbeClient = p.Client()
	t.Cleanup(func() { provider.ProbeClient = old })
}

func TestRouter_SendsASourceToTheProviderItsHostSpeaks(t *testing.T) {
	p := fakegh.NewProbe()
	p.GitLab("git.example.org", "team/foo")
	installProbe(t, p)
	m := manifest.New()
	m.Hosts["known.example.org"] = manifest.Host{Provider: provider.GitLab}
	router, _, _ := newRouter(&provider.Hosts{Manifest: m})

	for source, want := range map[string]string{
		"github.com/o/r":           "github",
		"gitlab.com/g/s/p":         "gitlab",
		"known.example.org/a/b":    "gitlab",
		"git.example.org/team/foo": "gitlab",
	} {
		rel, err := router.GetLatestRelease(context.Background(), source, provider.Spec{})
		if err != nil || rel.TagName != want {
			t.Errorf("%s went to %q, %v; want %s", source, rel.TagName, err, want)
		}
	}
	if _, err := router.GetLatestRelease(context.Background(), "nowhere.example.org/a/b", provider.Spec{}); err == nil {
		t.Error("a host nobody answers for must not be sent anywhere")
	}
	if _, err := router.GetLatestRelease(context.Background(), "not a source", provider.Spec{}); err == nil {
		t.Error("a malformed source is an error")
	}
}

func TestRouter_BatchGroupsByProviderAndKeepsTheOrderOfItems(t *testing.T) {
	router, _, _ := newRouter(&provider.Hosts{})
	items := []provider.BatchItem{
		{Key: "a", Source: "github.com/o/a"},
		{Key: "b", Source: "gitlab.com/g/b"},
		{Key: "c", Source: "github.com/o/c"},
		{Key: "d", Source: "bad"},
	}
	res := router.BatchLatestVersions(context.Background(), items, "")
	want := []string{"github:github.com/o/a", "gitlab:gitlab.com/g/b", "github:github.com/o/c"}
	for i, w := range want {
		if res[i].Key != items[i].Key || res[i].LatestTag != w || res[i].Err != nil {
			t.Errorf("result %d = %+v, want %s", i, res[i], w)
		}
	}
	if res[3].Key != "d" || res[3].Err == nil {
		t.Errorf("a malformed source fails on its own: %+v", res[3])
	}
}
