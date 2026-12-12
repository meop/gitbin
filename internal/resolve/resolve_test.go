package resolve_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/meop/golie/manifest"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/fakegitlab"
	"github.com/meop/gitbin/internal/gh"
	"github.com/meop/gitbin/internal/gitlab"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/resolve"
)

type env struct {
	gh       *fakegh.Server
	gl       *fakegitlab.Server
	probe    *fakegh.Probe
	manifest *config.Manifest
	hosts    *provider.Hosts
	registry config.Registry
	r        *resolve.Resolver
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GITBIN_TEST_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "AppData", "Local"))
	e := &env{gh: fakegh.New(t), gl: fakegitlab.New(t), probe: fakegh.NewProbe(), manifest: manifest.New(), registry: config.Registry{}}
	old := provider.ProbeClient
	provider.ProbeClient = e.probe.Client()
	t.Cleanup(func() { provider.ProbeClient = old })
	e.hosts = &provider.Hosts{Manifest: e.manifest}
	router := provider.NewRouter(e.hosts, map[string]provider.Provider{provider.GitHub: gh.New(), provider.GitLab: gitlab.New()})
	e.r = &resolve.Resolver{Router: router, Manifest: e.manifest, Registry: e.registry, Workers: 3}
	return e
}

func (e *env) release(host, repo string, tags ...string) {
	s := e.gh
	if host != "" {
		s = e.gh.Host(host)
	}
	for _, tag := range tags {
		s.AddRelease(repo, fakegh.Release{Tag: tag})
	}
}

func (e *env) add(name string, entry config.RegistryEntry) {
	e.registry.Add(name, entry)
	e.r.Registry = e.registry
}

func (e *env) ghe(host string) {
	e.manifest.Hosts[host] = manifest.Host{Provider: provider.GitHub}
}

func (e *env) glRelease(host, project string, tags ...string) {
	s := e.gl
	if host != "" {
		s = e.gl.Host(host)
	}
	for _, tag := range tags {
		s.AddRelease(project, fakegitlab.Release{Tag: tag})
	}
}

func (e *env) calls() int { return len(e.gh.Calls()) + len(e.gl.Calls()) + len(e.probe.Calls()) }

func sources(ms []resolve.Match) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Source)
	}
	return out
}

func hostsOf(rs []resolve.HostResult) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Host)
	}
	return out
}

func status(out resolve.Outcome, host string) resolve.Status {
	for _, r := range out.Results {
		if r.Host == host {
			return r.Status
		}
	}
	return -1
}

var ctx = context.Background()

func TestBareName_IsTheRegistrysAloneAndNeverLookedUp(t *testing.T) {
	e := newEnv(t)
	e.add("rg", config.RegistryEntry{Source: "github.com/BurntSushi/ripgrep", Aliases: []string{"ripgrep"}})
	e.manifest.Sources["bat"] = "github.com/sharkdp/bat"
	// a project that exists on a host is not a registry name
	e.release("", "junegunn/fzf", "v1.0.0")

	for typed, want := range map[string]string{
		"rg":      "github.com/BurntSushi/ripgrep",
		"ripgrep": "github.com/BurntSushi/ripgrep",
		"bat":     "github.com/sharkdp/bat",
		"gh":      "github.com/cli/cli",
	} {
		out, err := e.r.Resolve(ctx, typed, "")
		if err != nil || len(out.Matches) != 1 || out.Matches[0].Source != want {
			t.Errorf("%s: %+v, %v; want %s", typed, out.Matches, err, want)
		}
	}
	// an alias is another way to say the name, never another name to install under
	if out, _ := e.r.Resolve(ctx, "ripgrep", ""); out.Matches[0].Name != "rg" {
		t.Errorf("installed as %q, want rg", out.Matches[0].Name)
	}

	_, err := e.r.Resolve(ctx, "fzf", "")
	if err == nil || !strings.Contains(err.Error(), "org/project") {
		t.Errorf("an unknown bare name is skipped with guidance to give a slashed name: %v", err)
	}
	if n := e.calls(); n != 0 {
		t.Errorf("a bare name is never looked up remotely: %d requests", n)
	}
	if _, err := e.r.Resolve(ctx, "bad name", ""); err == nil {
		t.Error("a name with a space is not a name")
	}
}

func TestFullPath_OnAKnownHost(t *testing.T) {
	e := newEnv(t)
	e.add("rg", config.RegistryEntry{Source: "github.com/BurntSushi/ripgrep"})
	e.hosts.Registry = map[string]string{"gl.example.org": provider.GitLab}

	cases := []struct{ typed, name, source string }{
		{"github.com/sharkdp/bat", "bat", "github.com/sharkdp/bat"},
		// a registry source it equals exactly gives the registry's name
		{"github.com/BurntSushi/ripgrep", "rg", "github.com/BurntSushi/ripgrep"},
		// nested groups, and dots in them
		{"gitlab.com/group/subgroup/project", "project", "gitlab.com/group/subgroup/project"},
		{"gl.example.org/team.x/sub/tool", "tool", "gl.example.org/team.x/sub/tool"},
		{"github.com/vercel/next.js", "next.js", "github.com/vercel/next.js"},
	}
	for _, c := range cases {
		out, err := e.r.Resolve(ctx, c.typed, "")
		if err != nil || len(out.Matches) != 1 || out.Matches[0].Name != c.name || out.Matches[0].Source != c.source {
			t.Errorf("%s: %+v, %v; want %s as %s", c.typed, out.Matches, err, c.source, c.name)
		}
	}
	if n := e.calls(); n != 0 {
		t.Errorf("a full path is taken as given, with no lookup: %d requests", n)
	}
	for _, bad := range []string{"github.com/onlyone", "gitlab.com/"} {
		if _, err := e.r.Resolve(ctx, bad, ""); err == nil {
			t.Errorf("%s is not a project", bad)
		}
	}
}

func TestFirstComponentWithADot_IsProbedForAHost(t *testing.T) {
	e := newEnv(t)
	e.probe.GHE("ghe.example.com", "org/tool")

	out, err := e.r.Resolve(ctx, "ghe.example.com/org/tool", "")
	if err != nil || len(out.Matches) != 1 || out.Matches[0].Source != "ghe.example.com/org/tool" || out.Matches[0].Name != "tool" {
		t.Fatalf("%+v, %v", out.Matches, err)
	}
	// it is a host for this run only, until something is installed from it
	if _, known := e.hosts.Known("ghe.example.com"); known || len(e.manifest.Hosts) != 0 {
		t.Error("a probe is not kept")
	}
	e.hosts.Remember(e.manifest, "ghe.example.com")
	if e.manifest.Hosts["ghe.example.com"].Provider != provider.GitHub {
		t.Errorf("recorded once installed from: %v", e.manifest.Hosts)
	}
}

func TestFirstComponentWithADot_NoProviderMeansItIsAProjectPath(t *testing.T) {
	e := newEnv(t)
	e.probe.Up("my.group")
	e.release("", "my.group/proj", "v1.0.0")

	out, err := e.r.Resolve(ctx, "my.group/proj", "")
	if err != nil || len(out.Matches) != 1 || out.Matches[0].Source != "github.com/my.group/proj" {
		t.Fatalf("a dot alone does not make a host: %+v, %v", out.Matches, err)
	}
	if !strings.Contains(out.Note, "no supported provider") {
		t.Errorf("note = %q", out.Note)
	}

	// and when it then matches nothing, the note says why the first part was not a host
	out, err = e.r.Resolve(ctx, "my.group/missing", "")
	if err != nil || len(out.Matches) != 0 || !strings.Contains(out.Note, "my.group found no supported provider") {
		t.Errorf("%+v, %v", out, err)
	}

	// a host that fails to answer is no host either, and says so
	e.probe.Status("down.example.org", 503)
	out, err = e.r.Resolve(ctx, "down.example.org/a/b", "")
	if err != nil || len(out.Matches) != 0 || !strings.Contains(out.Note, "failed") {
		t.Errorf("%+v, %v", out, err)
	}
}

func TestAHostWithAPort_IsRejected(t *testing.T) {
	e := newEnv(t)
	e.probe.GitLab("git.example.org:8443", "a/b")
	for _, typed := range []string{"git.example.org:8443/a/b", "localhost:3000/a/b"} {
		if _, err := e.r.Resolve(ctx, typed, ""); err == nil || !strings.Contains(err.Error(), "port") {
			t.Errorf("%s: %v", typed, err)
		}
	}
	if n := e.calls(); n != 0 {
		t.Errorf("%d requests", n)
	}
}

func TestOrgProject_RegistrySourcesComeFirstInHostOrder(t *testing.T) {
	e := newEnv(t)
	e.ghe("ghe.example.com")
	e.add("zzz-tool", config.RegistryEntry{Source: "ghe.example.com/org/tool"})
	e.add("tool", config.RegistryEntry{Source: "github.com/org/tool"})
	e.add("other", config.RegistryEntry{Source: "github.com/org/other"})
	// the lookup would find a third, which the registry's answer makes unnecessary
	e.release("", "org/tool", "v1.0.0")

	out, err := e.r.Resolve(ctx, "org/tool", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(out.Matches); !slices.Equal(got, []string{"github.com/org/tool", "ghe.example.com/org/tool"}) {
		t.Errorf("matches %v, want github.com's first", got)
	}
	if out.Matches[0].Name != "tool" || out.Matches[1].Name != "zzz-tool" {
		t.Errorf("each installs under its registry key: %+v", out.Matches)
	}
	if n := e.calls(); n != 0 {
		t.Errorf("the registry answers with no lookup: %d requests", n)
	}
}

func TestOrgProject_LooksUpEveryKnownHostInHostOrder(t *testing.T) {
	e := newEnv(t)
	e.ghe("b.example.com")
	e.ghe("a.example.com")
	e.release("", "org/tool", "v1.0.0")
	e.release("a.example.com", "org/tool", "v2.0.0")
	e.release("b.example.com", "org/tool", "v3.0.0")
	e.release("b.example.com", "org/only-b", "v1.0.0")
	e.glRelease("", "org/tool", "v9.0.0")

	out, err := e.r.Resolve(ctx, "org/tool", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"github.com/org/tool", "gitlab.com/org/tool", "a.example.com/org/tool", "b.example.com/org/tool"}
	if got := sources(out.Matches); !slices.Equal(got, want) {
		t.Fatalf("matches %v, want %v", got, want)
	}
	for i, tag := range []string{"v1.0.0", "v9.0.0", "v2.0.0", "v3.0.0"} {
		if m := out.Matches[i]; m.Name != "tool" || m.Release == nil || m.Release.TagName != tag {
			t.Errorf("match %d: %+v", i, m)
		}
	}
	if len(out.Failed) != 0 {
		t.Errorf("failed %v", out.Failed)
	}
	if got := hostsOf(out.Results); !slices.Equal(got, []string{"github.com", "gitlab.com", "a.example.com", "b.example.com"}) {
		t.Errorf("results in host order: %v", got)
	}

	// GitLab answers for the project like any host: absent where it has none
	out, _ = e.r.Resolve(ctx, "org/only-b", "")
	if status(out, "gitlab.com") != resolve.Absent {
		t.Errorf("gitlab.com: %v", status(out, "gitlab.com"))
	}
	// one on a single host is one match
	if got := sources(out.Matches); !slices.Equal(got, []string{"b.example.com/org/only-b"}) {
		t.Errorf("%v", got)
	}
	if status(out, "github.com") != resolve.Absent {
		t.Errorf("github.com answered not found: %v", status(out, "github.com"))
	}
}

func TestOrgProject_NoMatchIsNoMatch(t *testing.T) {
	e := newEnv(t)
	e.ghe("ghe.example.com")
	out, err := e.r.Resolve(ctx, "nobody/nothing", "")
	if err != nil || len(out.Matches) != 0 || len(out.Failed) != 0 {
		t.Errorf("%+v, %v", out, err)
	}
	if status(out, "github.com") != resolve.Absent || status(out, "ghe.example.com") != resolve.Absent {
		t.Errorf("hosts that answered not found are absent: %+v", out.Results)
	}
}

func TestOrgProject_AFailedHostIsFailedNotAbsent(t *testing.T) {
	e := newEnv(t)
	e.ghe("ghe.example.com")
	e.release("", "org/tool", "v1.0.0")
	e.gh.Host("ghe.example.com").Fail = func(*http.Request) (int, string) { return 502, `{"message":"bad gateway"}` }

	out, err := e.r.Resolve(ctx, "org/tool", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(out.Matches); !slices.Equal(got, []string{"github.com/org/tool"}) {
		t.Errorf("matches %v", got)
	}
	if got := hostsOf(out.Failed); !slices.Equal(got, []string{"ghe.example.com"}) || out.Failed[0].Err == nil {
		t.Errorf("failed %v", out.Failed)
	}
	if status(out, "ghe.example.com") != resolve.Failed {
		t.Errorf("status %v", status(out, "ghe.example.com"))
	}
	// the failed host is behind the match, so the match is still the first row
	if ahead := out.FailedAhead(out.Matches[0]); len(ahead) != 0 {
		t.Errorf("failed ahead of github.com: %v", ahead)
	}
}

func TestOrgProject_AFailedHostAheadOfTheFirstMatch(t *testing.T) {
	e := newEnv(t)
	e.ghe("ghe.example.com")
	e.release("ghe.example.com", "org/tool", "v1.0.0")
	e.gh.Fail = func(r *http.Request) (int, string) {
		if strings.HasPrefix(r.URL.Path, "/repos/org/tool") {
			return 403, `{"message":"API rate limit exceeded"}`
		}
		return 0, ""
	}

	out, err := e.r.Resolve(ctx, "org/tool", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(out.Matches); !slices.Equal(got, []string{"ghe.example.com/org/tool"}) {
		t.Fatalf("matches %v", got)
	}
	ahead := out.FailedAhead(out.Matches[0])
	if got := hostsOf(ahead); !slices.Equal(got, []string{"github.com"}) || !provider.IsRateLimited(ahead[0].Err) {
		t.Errorf("failed ahead %v, want the rate limited github.com", ahead)
	}
}

func TestOrgProject_PathsOfGroupsAreNotGitHubProjects(t *testing.T) {
	e := newEnv(t)
	e.ghe("ghe.example.com")
	e.manifest.Hosts["gl.example.org"] = manifest.Host{Provider: provider.GitLab}

	out, err := e.r.Resolve(ctx, "group/subgroup/project", "")
	if err != nil || len(out.Matches) != 0 {
		t.Fatalf("%+v, %v", out, err)
	}
	if n := len(e.gh.Calls()) + len(e.gh.Host("ghe.example.com").Calls()); n != 0 {
		t.Errorf("GitHub's projects are owner/repo; a longer path needs no request to say it is not one: %d", n)
	}
	if status(out, "github.com") != resolve.Absent || status(out, "ghe.example.com") != resolve.Absent || status(out, "gl.example.org") != resolve.Absent {
		t.Errorf("%+v", out.Results)
	}
}

func TestOrgProject_ADottedProjectName(t *testing.T) {
	e := newEnv(t)
	e.release("", "vercel/next.js", "v14.0.0")
	out, err := e.r.Resolve(ctx, "vercel/next.js", "")
	if err != nil || len(out.Matches) != 1 || out.Matches[0].Source != "github.com/vercel/next.js" || out.Matches[0].Name != "next.js" {
		t.Errorf("%+v, %v", out.Matches, err)
	}
}

// a host matches when the project exists and has a release the request asks for
func TestOrgProject_AHostMatchesOnlyWithAReleaseTheRequestAsksFor(t *testing.T) {
	e := newEnv(t)
	e.ghe("ghe.example.com")
	e.release("", "org/tool", "v2.0.0")
	e.release("ghe.example.com", "org/tool", "v1.1.0", "v1.2.0")

	out, _ := e.r.Resolve(ctx, "org/tool", "1")
	if got := sources(out.Matches); !slices.Equal(got, []string{"ghe.example.com/org/tool"}) {
		t.Errorf("a pin of 1: %v", got)
	}
	if status(out, "github.com") != resolve.Absent || out.Matches[0].Release.TagName != "v1.2.0" {
		t.Errorf("%+v", out)
	}
	out, _ = e.r.Resolve(ctx, "org/tool", "2.0.0")
	if got := sources(out.Matches); !slices.Equal(got, []string{"github.com/org/tool"}) {
		t.Errorf("an exact version: %v", got)
	}
}

func TestFind_ListsEveryHostsResult(t *testing.T) {
	e := newEnv(t)
	e.ghe("ghe.example.com")
	e.ghe("down.example.com")
	e.release("", "org/tool", "v1.0.0")
	e.gh.Host("down.example.com").Fail = func(*http.Request) (int, string) { return 500, "boom" }

	out, err := e.r.Find(ctx, "org/tool")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]resolve.Status{}
	for _, r := range out.Results {
		got[r.Host] = r.Status
	}
	want := map[string]resolve.Status{
		"github.com":       resolve.Found,
		"gitlab.com":       resolve.Absent,
		"ghe.example.com":  resolve.Absent,
		"down.example.com": resolve.Failed,
	}
	if len(got) != len(want) {
		t.Fatalf("results %+v", out.Results)
	}
	for h, s := range want {
		if got[h] != s {
			t.Errorf("%s: %v, want %v", h, got[h], s)
		}
	}

	// a registry match answers with no lookup, as it does for add
	e.add("tool", config.RegistryEntry{Source: "github.com/org/tool"})
	before := e.calls()
	out, _ = e.r.Find(ctx, "org/tool")
	if len(out.Matches) != 1 || len(out.Results) != 0 || e.calls() != before {
		t.Errorf("%+v", out)
	}

	// a full path is looked at on its host alone
	out, _ = e.r.Find(ctx, "ghe.example.com/org/tool")
	if len(out.Results) != 1 || out.Results[0].Status != resolve.Absent {
		t.Errorf("%+v", out.Results)
	}
}

func TestFind_NothingIsKept(t *testing.T) {
	e := newEnv(t)
	e.probe.GHE("ghe.example.com", "org/tool")
	e.release("ghe.example.com", "org/tool", "v1.0.0")
	out, err := e.r.Find(ctx, "ghe.example.com/org/tool")
	if err != nil || len(out.Results) != 1 || out.Results[0].Status != resolve.Found {
		t.Fatalf("%+v, %v", out, err)
	}
	if len(e.manifest.Hosts) != 0 {
		t.Errorf("a probe during find is not kept: %v", e.manifest.Hosts)
	}
}

// Files that give one name different sources leave a pick in host order; the same source twice is one row.
func TestBareName_ADuplicateNameIsEveryDistinctSourceInHostOrder(t *testing.T) {
	e := newEnv(t)
	e.ghe("ghe.example.com")
	e.add("tool", config.RegistryEntry{Source: "ghe.example.com/org/tool"})
	e.add("tool", config.RegistryEntry{Source: "gitlab.com/org/tool"})
	e.add("tool", config.RegistryEntry{Source: "github.com/org/tool"})
	e.add("tool", config.RegistryEntry{Source: "github.com/org/tool"})

	out, err := e.r.Resolve(ctx, "tool", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"github.com/org/tool", "gitlab.com/org/tool", "ghe.example.com/org/tool"}
	if got := sources(out.Matches); !slices.Equal(got, want) {
		t.Errorf("matches %v, want %v", got, want)
	}
	for _, m := range out.Matches {
		if m.Name != "tool" {
			t.Errorf("each installs as the registry's key: %+v", m)
		}
	}
	if n := e.calls(); n != 0 {
		t.Errorf("a bare name is never looked up: %d requests", n)
	}
}

func TestBareName_InstalledIsOneSourceEvenWhenTheRegistryHasMore(t *testing.T) {
	e := newEnv(t)
	e.add("tool", config.RegistryEntry{Source: "github.com/org/tool"})
	e.add("tool", config.RegistryEntry{Source: "gitlab.com/org/tool"})
	e.manifest.Sources["tool"] = "gitlab.com/org/tool"
	out, err := e.r.Resolve(ctx, "tool", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(out.Matches); !slices.Equal(got, []string{"gitlab.com/org/tool"}) {
		t.Errorf("matches %v", got)
	}
}

// A host two registry files give different providers is unknown and not in the order, and any use of it says why.
func TestConflictedHost(t *testing.T) {
	e := newEnv(t)
	e.hosts.Conflicts = map[string]error{"git.example.org": errors.New("registry files disagree on the provider of host git.example.org")}
	e.manifest.Hosts["git.example.org"] = manifest.Host{Provider: provider.GitLab}
	e.add("foo", config.RegistryEntry{Source: "git.example.org/team/foo"})
	e.add("both", config.RegistryEntry{Source: "git.example.org/team/both"})
	e.add("both", config.RegistryEntry{Source: "github.com/team/both"})

	if _, ok := e.hosts.Known("git.example.org"); ok {
		t.Error("a conflicted host is known")
	}
	if slices.Contains(e.hosts.Order(), "git.example.org") {
		t.Errorf("a conflicted host is in the order: %v", e.hosts.Order())
	}
	// its only source reports the conflict, for a bare name and for a full path
	for _, typed := range []string{"foo", "git.example.org/team/foo", "git.example.org/x/y"} {
		_, err := e.r.Resolve(ctx, typed, "")
		if err == nil || !strings.Contains(err.Error(), "git.example.org") || !strings.Contains(err.Error(), "disagree") {
			t.Errorf("%s: err = %v, want the conflict", typed, err)
		}
	}
	// another source of the same name is still usable
	out, err := e.r.Resolve(ctx, "both", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(out.Matches); !slices.Equal(got, []string{"github.com/team/both"}) {
		t.Errorf("matches %v", got)
	}
	if n := e.calls(); n != 0 {
		t.Errorf("a conflicted host is not probed: %d requests", n)
	}
}
