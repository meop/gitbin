package cli

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meop/golie/manifest"
	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/golie/tidy"
)

type sourcesEnv struct {
	gh  *fakegh.Server
	ghe *fakegh.Server
	out *bytes.Buffer
}

func newSourcesEnv(t *testing.T) *sourcesEnv {
	t.Helper()
	withHome(t)
	writeSettings(t, &config.Settings{})
	writeManifest(t, &config.Manifest{
		Sources:  map[string]string{},
		Extracts: map[string]config.PackageEntry{},
		Hosts:    map[string]manifest.Host{"ghe.example.com": {Provider: provider.GitHub}},
	})
	e := &sourcesEnv{gh: fakeAPI(t), out: &bytes.Buffer{}}
	e.ghe = e.gh.Host("ghe.example.com")
	ui.SetOutput(e.out)
	ui.SetErrOutput(e.out)
	t.Cleanup(func() { ui.SetOutput(os.Stdout); ui.SetErrOutput(os.Stderr); ui.SetNonInteractive(false) })
	return e
}

func (e *sourcesEnv) init(t *testing.T) *cmdInit {
	t.Helper()
	ci, err := initCommand(context.Background(), cmdOptions{Manifest: true, GH: true, Registry: true})
	if err != nil {
		t.Fatal(err)
	}
	return ci
}

func (e *sourcesEnv) rate(host *fakegh.Server) {
	host.Fail = func(*http.Request) (int, string) { return 403, `{"message":"API rate limit exceeded"}` }
}

func release(tag string) fakegh.Release { return fakegh.Release{Tag: tag} }

func TestChooseSource_OneMatchIsTakenWithItsRelease(t *testing.T) {
	e := newSourcesEnv(t)
	e.gh.AddRelease("org/tool", release("v1.2.0"))
	ci := e.init(t)

	p, err := chooseSource(context.Background(), ci, "org/tool", "")
	if err != nil || p.name != "tool" || p.source != "github.com/org/tool" || p.release == nil || p.release.TagName != "v1.2.0" {
		t.Errorf("%+v, %v", p, err)
	}
	rel, err := releaseOf(context.Background(), ci.client, p, "")
	if err != nil || rel.TagName != "v1.2.0" {
		t.Errorf("%+v, %v", rel, err)
	}
	if n := len(e.gh.Calls()); n != 1 {
		t.Errorf("the lookup's release is not asked for again: %v", e.gh.Calls())
	}
}

func TestChooseSource_SeveralMatchesAreANumberedPickInHostOrder(t *testing.T) {
	e := newSourcesEnv(t)
	e.gh.AddRelease("org/tool", release("v1.0.0"))
	e.ghe.AddRelease("org/tool", release("v2.0.0"))
	ci := e.init(t)

	ui.SetInput(strings.NewReader("2\n"))
	p, err := chooseSource(context.Background(), ci, "org/tool", "")
	if err != nil || p.source != "ghe.example.com/org/tool" {
		t.Fatalf("%+v, %v", p, err)
	}
	out := e.out.String()
	i1, i2 := strings.Index(out, "1) github.com/org/tool 1.0.0"), strings.Index(out, "2) ghe.example.com/org/tool 2.0.0")
	if i1 < 0 || i2 < i1 {
		t.Errorf("rows in host order, with versions:\n%s", out)
	}

	ui.SetInput(strings.NewReader("0\n"))
	if _, err := chooseSource(context.Background(), ci, "org/tool", ""); err == nil {
		t.Error("0 skips")
	}
}

// A bare name two registry files give different sources is a numbered pick, and -y takes the first row.
func TestChooseSource_ADuplicateRegistryNameIsANumberedPick(t *testing.T) {
	e := newSourcesEnv(t)
	writeRegistryTOML(t, "[pkg.tool]\nsource = \"ghe.example.com/org/tool\"\n")
	base, _ := store.RegistryBaseDir()
	if err := os.WriteFile(filepath.Join(base, "test", "other.toml"), []byte("[pkg.tool]\nsource = \"github.com/org/tool\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ci := e.init(t)

	ui.SetInput(strings.NewReader("2\n"))
	p, err := chooseSource(context.Background(), ci, "tool", "")
	if err != nil || p.name != "tool" || p.source != "ghe.example.com/org/tool" {
		t.Fatalf("%+v, %v", p, err)
	}
	if out := e.out.String(); !strings.Contains(out, "1) github.com/org/tool") || !strings.Contains(out, "2) ghe.example.com/org/tool") {
		t.Errorf("rows in host order:\n%s", out)
	}

	setYes(true)
	t.Cleanup(func() { setYes(false) })
	if p, err := chooseSource(context.Background(), ci, "tool", ""); err != nil || p.source != "github.com/org/tool" {
		t.Errorf("-y takes the first row: %+v, %v", p, err)
	}
	if n := len(e.gh.Calls()); n != 0 {
		t.Errorf("a bare name is not looked up: %v", e.gh.Calls())
	}
}

// A host two registry files disagree on is reported, naming the host, providers and files, wherever used.
func TestChooseSource_AConflictedRegistryHostIsReported(t *testing.T) {
	e := newSourcesEnv(t)
	writeRegistryTOML(t, "[pkg.foo]\nsource = \"git.example.org/team/foo\"\n[host.\"git.example.org\"]\nprovider = \"gitlab\"\n")
	base, _ := store.RegistryBaseDir()
	if err := os.WriteFile(filepath.Join(base, "test", "other.toml"), []byte("[host.\"git.example.org\"]\nprovider = \"github\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ci := e.init(t)
	_, err := chooseSource(context.Background(), ci, "foo", "")
	if err == nil {
		t.Fatal("expected the conflict")
	}
	for _, want := range []string{"git.example.org", "gitlab in test/registry.toml", "github in test/other.toml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q lacks %q", err, want)
		}
	}
}

func TestChooseSource_YesTakesTheFirstRow(t *testing.T) {
	e := newSourcesEnv(t)
	e.gh.AddRelease("org/tool", release("v1.0.0"))
	e.ghe.AddRelease("org/tool", release("v2.0.0"))
	ci := e.init(t)
	setYes(true)
	t.Cleanup(func() { setYes(false) })

	p, err := chooseSource(context.Background(), ci, "org/tool", "")
	if err != nil || p.source != "github.com/org/tool" {
		t.Errorf("%+v, %v", p, err)
	}
	if strings.Contains(e.out.String(), "select a source") {
		t.Errorf("--yes asks nothing:\n%s", e.out.String())
	}
}

func TestChooseSource_YesSkipsTheNameWhenAHostAheadOfTheFirstMatchFailed(t *testing.T) {
	e := newSourcesEnv(t)
	e.ghe.AddRelease("org/tool", release("v2.0.0"))
	e.rate(e.gh)
	ci := e.init(t)
	setYes(true)
	t.Cleanup(func() { setYes(false) })

	_, err := chooseSource(context.Background(), ci, "org/tool", "")
	if err == nil || !strings.Contains(err.Error(), "github.com failed") {
		t.Errorf("the row --yes would take is unknown: %v", err)
	}

	// without --yes the user sees the failure beside what the others found, and chooses
	setYes(false)
	ui.SetInput(strings.NewReader("1\n"))
	e.out.Reset()
	p, err := chooseSource(context.Background(), ci, "org/tool", "")
	if err != nil || p.source != "ghe.example.com/org/tool" {
		t.Fatalf("%+v, %v", p, err)
	}
	if out := e.out.String(); !strings.Contains(out, "org/tool: github.com:") || !strings.Contains(out, "rate limit") {
		t.Errorf("the failed host is reported as failed:\n%s", out)
	}
}

func TestChooseSource_AFailedHostBehindTheMatchDoesNotStopYes(t *testing.T) {
	e := newSourcesEnv(t)
	e.gh.AddRelease("org/tool", release("v1.0.0"))
	e.ghe.Fail = func(*http.Request) (int, string) { return 502, `{"message":"bad gateway"}` }
	ci := e.init(t)
	setYes(true)
	t.Cleanup(func() { setYes(false) })

	p, err := chooseSource(context.Background(), ci, "org/tool", "")
	if err != nil || p.source != "github.com/org/tool" {
		t.Errorf("%+v, %v", p, err)
	}
	if !strings.Contains(e.out.String(), "ghe.example.com") {
		t.Errorf("its failure is still shown:\n%s", e.out.String())
	}
}

func TestChooseSource_SeveralMatchesWithNobodyToAsk(t *testing.T) {
	e := newSourcesEnv(t)
	e.gh.AddRelease("org/tool", release("v1.0.0"))
	e.ghe.AddRelease("org/tool", release("v2.0.0"))
	ci := e.init(t)
	ui.SetNonInteractive(true)

	_, err := chooseSource(context.Background(), ci, "org/tool", "")
	if err == nil || !strings.Contains(err.Error(), "--yes") || !strings.Contains(err.Error(), "ghe.example.com/org/tool") {
		t.Errorf("%v", err)
	}
}

func TestChooseSource_NoMatchSaysWhichHostsFailedAndWhichAreAbsent(t *testing.T) {
	e := newSourcesEnv(t)
	e.ghe.Fail = func(*http.Request) (int, string) { return 502, `{"message":"bad gateway"}` }
	ci := e.init(t)

	_, err := chooseSource(context.Background(), ci, "org/missing", "")
	if err == nil {
		t.Fatal("nothing matches")
	}
	msg := err.Error()
	if !strings.Contains(msg, "could not be checked on ghe.example.com") || !strings.Contains(msg, "not found on github.com") || strings.Contains(msg, "not found on github.com, ghe") {
		t.Errorf("a failed host is not an absent one: %s", msg)
	}

	if _, err := chooseSource(context.Background(), ci, "unknownbare", ""); err == nil || !strings.Contains(err.Error(), "org/project") {
		t.Errorf("an unknown bare name points at the slashed forms: %v", err)
	}
}

func TestChooseSource_AProbedHostIsRecordedOnlyOnceInstalledFrom(t *testing.T) {
	e := newSourcesEnv(t)
	probe := fakegh.NewProbe()
	probe.GHE("ghe2.example.com", "org/tool")
	old := provider.ProbeClient
	provider.ProbeClient = probe.Client()
	t.Cleanup(func() { provider.ProbeClient = old })
	e.gh.Host("ghe2.example.com").AddRelease("org/tool", release("v1.0.0"))
	ci := e.init(t)

	p, err := chooseSource(context.Background(), ci, "ghe2.example.com/org/tool", "")
	if err != nil || p.name != "tool" || p.source != "ghe2.example.com/org/tool" {
		t.Fatalf("%+v, %v", p, err)
	}
	rel, err := releaseOf(context.Background(), ci.client, p, "")
	if err != nil || rel.TagName != "v1.0.0" {
		t.Fatalf("the probed host is served by the GitHub provider: %+v, %v", rel, err)
	}
	if len(ci.manifest.Hosts) != 1 {
		t.Errorf("a probe alone is not kept: %v", ci.manifest.Hosts)
	}
	ci.manifest.Sources[p.name] = p.source
	ci.hosts.Remember(ci.manifest, hostOf(p.source))
	if got := ci.manifest.Hosts["ghe2.example.com"].Provider; got != provider.GitHub {
		t.Errorf("recorded: %v", ci.manifest.Hosts)
	}
	// and a host in the registry or built in never is
	ci.hosts.Remember(ci.manifest, "github.com")
	if _, ok := ci.manifest.Hosts["github.com"]; ok {
		t.Error("github.com is built in")
	}
}

func TestRunFind_ListsEachHostsResultForAnOrgProject(t *testing.T) {
	e := newSourcesEnv(t)
	e.gh.AddRelease("org/tool", release("v1.0.0"))
	e.ghe.Fail = func(*http.Request) (int, string) { return 500, `{"message":"boom"}` }

	if err := runFind(nil, []string{"org/tool"}); err != nil {
		t.Fatal(err)
	}
	out := e.out.String()
	for _, want := range []string{"github.com", "found 1.0.0", "ghe.example.com", "failed: ", "boom"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "github.com") > strings.Index(out, "ghe.example.com") {
		t.Errorf("host order:\n%s", out)
	}

	// nothing is installed or recorded, and a name nobody holds is no longer searched for
	e.out.Reset()
	writeRegistryTOML(t, aliasedRegistry)
	if err := runFind(nil, []string{"nosuchtool"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.out.String(), "no registry packages matching") {
		t.Errorf("%s", e.out.String())
	}
	for _, c := range e.gh.Calls() {
		if strings.Contains(c, "search") {
			t.Errorf("find does not search GitHub: %v", e.gh.Calls())
		}
	}
}

func TestRunInfo_AnOrgProjectIsLookedUpOnTheHosts(t *testing.T) {
	e := newSourcesEnv(t)
	e.gh.AddRelease("org/tool", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: "tool-1.0.0.tar.gz", Body: []byte("x")}}})
	setYes(true)
	t.Cleanup(func() { setYes(false) })

	if err := runInfo(cmdWithContext(), []string{"org/tool"}); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if out := e.out.String(); !strings.Contains(out, "github.com/org/tool") || !strings.Contains(out, "tool-1.0.0.tar.gz") {
		t.Errorf("%s", out)
	}
}

func TestTidy_DropsHostsNoSourceIsOn(t *testing.T) {
	newSourcesEnv(t)
	setYes(true)
	t.Cleanup(func() { setYes(false) })
	m := &config.Manifest{
		Sources:  map[string]string{"tool": "ghe.example.com/org/tool"},
		Extracts: map[string]config.PackageEntry{},
		Hosts: map[string]manifest.Host{
			"ghe.example.com":    {Provider: provider.GitHub},
			"unused.example.org": {Provider: provider.GitLab},
		},
	}
	writeManifest(t, m)

	setDryRun(true)
	if cleanOrphanedHosts(m, config.Registry{}); len(m.Hosts) != 2 {
		t.Errorf("a dry run drops nothing: %v", m.Hosts)
	}
	setDryRun(false)
	if !cleanOrphanedHosts(m, config.Registry{}) {
		t.Error("something was tidied")
	}
	if _, ok := m.Hosts["unused.example.org"]; ok || len(m.Hosts) != 1 {
		t.Errorf("only the host in use stays: %v", m.Hosts)
	}
	saved, err := config.LoadManifest()
	if err != nil || len(saved.Hosts) != 1 {
		t.Errorf("saved %v, %v", saved.Hosts, err)
	}
	if got := tidy.FindOrphanHosts(m); len(got) != 0 {
		t.Errorf("%v", got)
	}
	if cleanOrphanedHosts(m, config.Registry{}) {
		t.Error("nothing is left to tidy")
	}
}

// A host in use loses its manifest entry once the registry states it; a conflicted host keeps it.
func TestTidy_DropsHostsTheRegistryNowStates(t *testing.T) {
	newSourcesEnv(t)
	setYes(true)
	t.Cleanup(func() { setYes(false) })
	m := &config.Manifest{
		Sources:  map[string]string{"a": "stated.example.org/o/a", "b": "disputed.example.org/o/b", "c": "probed.example.org/o/c"},
		Extracts: map[string]config.PackageEntry{},
		Hosts: map[string]manifest.Host{
			"stated.example.org":   {Provider: provider.GitLab},
			"disputed.example.org": {Provider: provider.GitLab},
			"probed.example.org":   {Provider: provider.GitHub},
		},
	}
	writeManifest(t, m)
	reg := config.Registry{
		Hosts:     map[string]string{"stated.example.org": provider.GitLab},
		Conflicts: map[string]config.HostConflict{"disputed.example.org": {Host: "disputed.example.org"}},
	}

	setDryRun(true)
	if cleanOrphanedHosts(m, reg); len(m.Hosts) != 3 {
		t.Errorf("a dry run drops nothing: %v", m.Hosts)
	}
	setDryRun(false)
	if !cleanOrphanedHosts(m, reg) {
		t.Error("something was tidied")
	}
	if _, ok := m.Hosts["stated.example.org"]; ok || len(m.Hosts) != 2 {
		t.Errorf("only the registry-stated host goes: %v", m.Hosts)
	}
	saved, err := config.LoadManifest()
	if err != nil || len(saved.Hosts) != 2 {
		t.Errorf("saved %v, %v", saved.Hosts, err)
	}
}

func TestRunRemove_DropsTheHostOfTheLastSourceOnIt(t *testing.T) {
	newSourcesEnv(t)
	setYes(true)
	t.Cleanup(func() { setYes(false) })
	writeManifest(t, &config.Manifest{
		Sources: map[string]string{
			"tool":  "ghe.example.com/org/tool",
			"other": "ghe.example.com/org/other",
		},
		Extracts: map[string]config.PackageEntry{"tool": {Version: "1.0.0"}, "other": {Version: "1.0.0"}},
		Hosts:    map[string]manifest.Host{"ghe.example.com": {Provider: provider.GitHub}},
	})

	if err := runRemove(nil, []string{"tool"}); err != nil {
		t.Fatal(err)
	}
	m, _ := config.LoadManifest()
	if _, ok := m.Hosts["ghe.example.com"]; !ok {
		t.Error("another source is still on the host")
	}
	if err := runRemove(nil, []string{"other"}); err != nil {
		t.Fatal(err)
	}
	m, _ = config.LoadManifest()
	if len(m.Hosts) != 0 {
		t.Errorf("no source is on the host any more: %v", m.Hosts)
	}
}
