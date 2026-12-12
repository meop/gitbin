package provider_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/meop/golie/manifest"

	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/token"
)

func TestHosts_LookupOrder(t *testing.T) {
	p := fakegh.NewProbe()
	p.GHE("ghe.example.com", "o/r")
	installProbe(t, p)
	ctx := context.Background()

	m := manifest.New()
	m.Hosts["both.example.org"] = manifest.Host{Provider: provider.GitLab}
	m.Hosts["only-manifest.example.org"] = manifest.Host{Provider: provider.GitHub}
	h := &provider.Hosts{
		Registry: map[string]string{
			// the built-in answer is not the registry's to change
			"github.com": provider.GitLab,
			// the registry corrects the manifest
			"both.example.org":          provider.GitHub,
			"only-registry.example.org": provider.GitLab,
		},
		Manifest: m,
	}
	cases := map[string]string{
		"github.com":                provider.GitHub,
		"gitlab.com":                provider.GitLab,
		"both.example.org":          provider.GitHub,
		"only-registry.example.org": provider.GitLab,
		"only-manifest.example.org": provider.GitHub,
	}
	for host, want := range cases {
		got, err := h.Provider(ctx, host, "o/r")
		if err != nil || got != want {
			t.Errorf("%s: %q, %v; want %s", host, got, err, want)
		}
	}
	if n := len(p.Calls()); n != 0 {
		t.Errorf("a known host is never probed: %v", p.Calls())
	}

	got, err := h.Provider(ctx, "ghe.example.com", "o/r")
	if err != nil || got != provider.GitHub {
		t.Errorf("ghe.example.com: %q, %v; want a probe to find github", got, err)
	}
	if _, known := h.Known("ghe.example.com"); known {
		t.Error("a probed host is not a known one")
	}
}

func TestHosts_HostOrder(t *testing.T) {
	m := manifest.New()
	m.Hosts["zeta.example.org"] = manifest.Host{Provider: provider.GitLab}
	m.Hosts["alpha.example.org"] = manifest.Host{Provider: provider.GitHub}
	h := &provider.Hosts{Registry: map[string]string{"mid.example.org": provider.GitLab, "gitlab.com": provider.GitLab}, Manifest: m}
	want := []string{"github.com", "gitlab.com", "alpha.example.org", "mid.example.org", "zeta.example.org"}
	if got := h.Order(); !slices.Equal(got, want) {
		t.Errorf("Order() = %v, want %v", got, want)
	}
	if got := (&provider.Hosts{}).Order(); !slices.Equal(got, []string{"github.com", "gitlab.com"}) {
		t.Errorf("with nothing else known: %v", got)
	}
}

func TestHosts_AHostWithAPortIsTurnedAway(t *testing.T) {
	p := fakegh.NewProbe()
	p.GitLab("git.example.org:8443", "a/b")
	installProbe(t, p)
	h := &provider.Hosts{}
	if _, err := h.Provider(context.Background(), "git.example.org:8443", "a/b"); err == nil {
		t.Error("a host with a port is unsupported")
	}
	if len(p.Calls()) != 0 {
		t.Errorf("and is never asked: %v", p.Calls())
	}
	if err := provider.ValidHost("localhost:3000"); err == nil {
		t.Error("ValidHost accepted a port")
	}
}

func TestProbe_AsksGitLabThenGitHubEnterprise(t *testing.T) {
	p := fakegh.NewProbe()
	p.GitLab("gl.example.org", "group/subgroup/project")
	p.GHE("ghe.example.org", "org/repo")
	p.Up("neither.example.org")
	ctx := context.Background()
	client := p.Client()

	got, err := provider.Probe(ctx, client, "gl.example.org", "group/subgroup/project")
	if err != nil || got != provider.GitLab {
		t.Errorf("gitlab: %q, %v", got, err)
	}
	// the path is URL-encoded as one segment
	if calls := p.Calls(); !slices.Equal(calls, []string{"gl.example.org /api/v4/projects/group%2Fsubgroup%2Fproject"}) {
		t.Errorf("GitLab was asked %v", calls)
	}

	got, err = provider.Probe(ctx, client, "ghe.example.org", "org/repo")
	if err != nil || got != provider.GitHub {
		t.Errorf("ghe: %q, %v", got, err)
	}
	calls := p.Calls()
	if calls[len(calls)-2] != "ghe.example.org /api/v4/projects/org%2Frepo" || calls[len(calls)-1] != "ghe.example.org /api/v3/repos/org/repo" {
		t.Errorf("GitLab is asked first, then GitHub Enterprise: %v", calls)
	}

	// a GHE.com tenant's API has its own host
	if _, err := provider.Probe(ctx, client, "tenant.ghe.com", "o/r"); err == nil {
		t.Error("a host nothing is known of cannot answer")
	}
	if calls := p.Calls(); calls[len(calls)-1] != "api.tenant.ghe.com /repos/o/r" {
		t.Errorf("a GHE.com tenant is asked at api.<tenant>.ghe.com: %v", calls)
	}

	if _, err := provider.Probe(ctx, client, "neither.example.org", "a/b"); !errors.Is(err, provider.ErrNoProvider) {
		t.Errorf("a host that answers 404 to both has no supported provider: %v", err)
	}
}

func TestProbe_AFailingHostIsNotAnUnsupportedOne(t *testing.T) {
	p := fakegh.NewProbe()
	p.Status("down.example.org", 503)
	p.Status("limited.example.org", 429)
	for host, rate := range map[string]bool{"down.example.org": false, "limited.example.org": true} {
		_, err := provider.Probe(context.Background(), p.Client(), host, "a/b")
		if err == nil || errors.Is(err, provider.ErrNoProvider) {
			t.Errorf("%s: %v; want the failure, not 'unsupported'", host, err)
		}
		if provider.IsRateLimited(err) != rate {
			t.Errorf("%s: rate limited = %v", host, !rate)
		}
	}
}

func TestHosts_AProbeLastsTheRunAndIsRecordedOnlyOnRequest(t *testing.T) {
	p := fakegh.NewProbe()
	p.GitLab("gl.example.org", "a/b")
	p.GHE("ghe.example.org", "a/b")
	installProbe(t, p)
	ctx := context.Background()
	m := manifest.New()
	h := &provider.Hosts{Manifest: m}

	for range 3 {
		if got, err := h.Provider(ctx, "gl.example.org", "a/b"); err != nil || got != provider.GitLab {
			t.Fatalf("%q, %v", got, err)
		}
	}
	if n := len(p.Calls()); n != 1 {
		t.Errorf("a host is probed once a run: %d requests", n)
	}
	if _, err := h.Provider(ctx, "ghe.example.org", "a/b"); err != nil {
		t.Fatal(err)
	}

	// nothing is kept until something is installed from the host
	if len(m.Hosts) != 0 {
		t.Fatalf("probes are not kept on their own: %v", m.Hosts)
	}
	h.Remember(m, "gl.example.org")
	if m.Hosts["gl.example.org"].Provider != provider.GitLab {
		t.Errorf("an installed-from probed host is recorded: %v", m.Hosts)
	}
	if _, ok := m.Hosts["ghe.example.org"]; ok {
		t.Error("a host nothing is installed from is not")
	}
	// built in, and never probed, are not recorded
	h.Remember(m, "github.com")
	h.Remember(m, "never-probed.example.org")
	if len(m.Hosts) != 1 {
		t.Errorf("only the one host is recorded: %v", m.Hosts)
	}

	// a recorded host is known the next run, so it is not probed again
	next := &provider.Hosts{Manifest: m}
	before := len(p.Calls())
	if got, err := next.Provider(ctx, "gl.example.org", "a/b"); err != nil || got != provider.GitLab {
		t.Errorf("%q, %v", got, err)
	}
	if len(p.Calls()) != before {
		t.Error("a host in the manifest is not probed")
	}
}

func TestHosts_RememberKeepsNoHostTheRegistryStates(t *testing.T) {
	p := fakegh.NewProbe()
	installProbe(t, p)
	m := manifest.New()
	h := &provider.Hosts{Registry: map[string]string{"gl.example.org": provider.GitLab}, Manifest: m}
	if _, err := h.Provider(context.Background(), "gl.example.org", "a/b"); err != nil {
		t.Fatal(err)
	}
	h.Remember(m, "gl.example.org")
	if len(m.Hosts) != 0 {
		t.Errorf("the registry already states this host: %v", m.Hosts)
	}
}

// A host the registry's files disagree on is neither known nor ordered, even when the manifest states it, is never
// probed, and any use of it reports the conflict.
func TestHosts_ConflictedHostIsUnusable(t *testing.T) {
	p := fakegh.NewProbe()
	installProbe(t, p)
	conflict := errors.New("registry files disagree on the provider of host x.example.org")
	m := manifest.New()
	m.Hosts["x.example.org"] = manifest.Host{Provider: provider.GitLab}
	h := &provider.Hosts{
		Registry:  map[string]string{"ok.example.org": provider.GitLab},
		Conflicts: map[string]error{"x.example.org": conflict, "github.com": conflict},
		Manifest:  m,
	}
	if _, ok := h.Known("x.example.org"); ok {
		t.Error("a conflicted host is known")
	}
	if got := h.Order(); !slices.Equal(got, []string{"github.com", "gitlab.com", "ok.example.org"}) {
		t.Errorf("order %v", got)
	}
	if _, err := h.Provider(context.Background(), "x.example.org", "o/r"); !errors.Is(err, conflict) {
		t.Errorf("err = %v, want the conflict", err)
	}
	if err := h.Conflict("x.example.org"); !errors.Is(err, conflict) {
		t.Errorf("Conflict = %v", err)
	}
	// a built-in host is not the registry's to make unusable
	if err := h.Conflict("github.com"); err != nil {
		t.Errorf("Conflict(github.com) = %v", err)
	}
	if n := len(p.Calls()); n != 0 {
		t.Errorf("a conflicted host is not probed: %v", p.Calls())
	}
}

// a host's own token is used to probe it, and that host alone; any other host is probed anonymously
func TestProbe_UsesTheHostsOwnSavedToken(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GITBIN_TEST_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("GH_HOST", "")
	p := fakegh.NewProbe()
	p.GitLab("private.example.org", "team/tool")
	p.Private("private.example.org", "glpat-own")
	p.GitLab("public.example.org", "team/tool")
	ctx := context.Background()

	if _, err := provider.Probe(ctx, p.Client(), "private.example.org", "team/tool"); !errors.Is(err, provider.ErrNoProvider) {
		t.Errorf("a private host with no token of ours is not found: %v", err)
	}
	if _, err := token.Save("private.example.org", "glpat-own"); err != nil {
		t.Fatal(err)
	}
	if got, err := provider.Probe(ctx, p.Client(), "private.example.org", "team/tool"); err != nil || got != provider.GitLab {
		t.Errorf("%q, %v", got, err)
	}
	// the token is that host's: the fake fails any probe that sends one elsewhere
	if got, err := provider.Probe(ctx, p.Client(), "public.example.org", "team/tool"); err != nil || got != provider.GitLab {
		t.Errorf("%q, %v", got, err)
	}
}
