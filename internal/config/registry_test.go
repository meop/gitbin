package config

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/store"
)

func writeRegistryFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func registryBase(t *testing.T) string {
	t.Helper()
	base, err := store.RegistryBaseDir()
	if err != nil {
		t.Fatal(err)
	}
	return base
}

func pkgBody(name, source string) string {
	return "[pkg." + name + "]\nsource = \"" + source + "\"\n"
}

func TestLoadRegistry_Empty(t *testing.T) {
	withHome(t)
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(reg.Pkgs) != 0 || len(reg.Hosts) != 0 || len(reg.Conflicts) != 0 {
		t.Errorf("expected an empty registry, got %+v", reg)
	}
}

// Any name, any depth, and nothing that is not .toml.
func TestLoadRegistry_ReadsEveryTOMLFileBelowRegistry(t *testing.T) {
	withHome(t)
	base := registryBase(t)
	writeRegistryFile(t, base, "mine.toml", pkgBody("a", "github.com/o/a"))
	writeRegistryFile(t, filepath.Join(base, "github.com", "o", "r"), "registry.toml", pkgBody("b", "github.com/o/b"))
	writeRegistryFile(t, filepath.Join(base, "github.com", "o", "r", "deep"), "other.toml", pkgBody("c", "github.com/o/c"))
	writeRegistryFile(t, base, "repo.toml.bak", "not toml at all {{{")
	writeRegistryFile(t, base, "notes.txt", "not toml at all {{{")
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := reg.Names(); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("names = %v", got)
	}
}

func TestLoadRegistry_TableForm(t *testing.T) {
	withHome(t)
	writeRegistryFile(t, registryBase(t), "a.toml", `
[pkg.fzf]
source = "github.com/junegunn/fzf"
descr = "Command-line fuzzy finder."
aliases = ["fuzzy", ""]

[pkg.bat]
source = "github.com/sharkdp/bat"

[host."git.example.org"]
provider = "gitlab"
`)
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	fzf := reg.Entry("fzf")
	if fzf.Source != "github.com/junegunn/fzf" || fzf.Descr != "Command-line fuzzy finder." || !slices.Equal(fzf.Aliases, []string{"fuzzy"}) {
		t.Errorf("table entry: got %+v", fzf)
	}
	if bat := reg.Entry("bat"); bat.Source != "github.com/sharkdp/bat" || bat.Descr != "" || len(bat.Aliases) != 0 {
		t.Errorf("descr-less table entry: got %+v", bat)
	}
	if reg.Hosts["git.example.org"] != "gitlab" {
		t.Errorf("hosts = %v", reg.Hosts)
	}
}

func TestLoadRegistry_InvalidTOML_Fatal(t *testing.T) {
	withHome(t)
	writeRegistryFile(t, filepath.Join(registryBase(t), "bad"), "x.toml", "fzf = \"unterminated\ninvalid toml {{{\n")
	if _, err := LoadRegistry(); err == nil {
		t.Error("expected error for invalid TOML, got nil")
	}
}

func TestParseRegistryFile_RefusesWhatItDoesNotKnow(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"unknown top-level key", "[fzf]\nsource = \"github.com/junegunn/fzf\"\n", "unknown key"},
		{"old flat form", "fzf = \"github.com/junegunn/fzf\"\n", "unknown key"},
		{"unknown top-level table beside pkg", pkgBody("a", "github.com/o/a") + "[repo.x]\nsource = \"a\"\n", "unknown key"},
		{"unknown pkg field", "[pkg.fzf]\nsource = \"github.com/junegunn/fzf\"\nhomepage = \"x\"\n", "unknown key pkg.fzf.homepage"},
		{"uri is gone", "[pkg.fzf]\nuri = \"github.com/junegunn/fzf\"\n", "unknown key pkg.fzf.uri"},
		{"unknown host field", "[host.\"h.example\"]\nprovider = \"gitlab\"\ntoken = \"x\"\n", "unknown key"},
		{"missing source", "[pkg.fzf]\ndescr = \"x\"\n", "pkg.fzf has no source"},
		{"empty source", "[pkg.fzf]\nsource = \"\"\n", "pkg.fzf has no source"},
		{"wrong type", "[pkg.fzf]\nsource = \"github.com/junegunn/fzf\"\naliases = [7]\n", ""},
		{"pkg not a table", "pkg = 42\n", "pkg is not a table"},
		{"pkg entry not a table", "[pkg]\nfzf = \"github.com/junegunn/fzf\"\n", "pkg.fzf is not a table"},
		{"host without provider", "[host.\"h.example\"]\n", "provider"},
		{"unsupported provider", "[host.\"h.example\"]\nprovider = \"gitea\"\n", "provider"},
		{"tag without a version", "[pkg.jq]\nsource = \"github.com/jqlang/jq\"\ntag = \"jq-\"\n", "malformed x.toml: pkg.jq: tag \"jq-\" must contain {version} exactly once"},
		{"tag with two versions", "[pkg.jq]\nsource = \"github.com/jqlang/jq\"\ntag = \"{version}-{version}\"\n", "pkg.jq: tag"},
		{"pointer with a path", "[pkg.llama]\nsource = \"github.com/ggml-org/llama.cpp\"\npointer = \"a/nightly-tag.txt\"\n", "pkg.llama: pointer"},
	}
	for _, c := range cases {
		_, err := parseRegistryFile([]byte(c.body), "x.toml")
		if err == nil {
			t.Errorf("%s: accepted %q", c.name, c.body)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q lacks %q", c.name, err, c.want)
		}
	}
}

func TestParseRegistryFile_Aliases(t *testing.T) {
	f, err := parseRegistryFile([]byte(`
[pkg.rg]
source = "github.com/BurntSushi/ripgrep"
descr = "Line-oriented regex search tool."
aliases = ["ripgrep", ""]

[pkg.fzf]
source = "github.com/junegunn/fzf"
`), "x.toml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := f.pkgs["rg"].Aliases; len(got) != 1 || got[0] != "ripgrep" {
		t.Errorf("aliases: got %v", got)
	}
	if got := f.pkgs["fzf"].Aliases; len(got) != 0 {
		t.Errorf("an entry without aliases has none: got %v", got)
	}
}

func TestParseRegistryFile_TagAndPointer(t *testing.T) {
	f, err := parseRegistryFile([]byte(`
[pkg.jq]
source = "github.com/jqlang/jq"
tag = "jq-{version}"

[pkg.llama]
source = "github.com/ggml-org/llama.cpp"
pointer = "nightly-tag.txt"

[pkg.fzf]
source = "github.com/junegunn/fzf"
`), "x.toml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := f.pkgs["jq"]; got.Tag != "jq-{version}" || got.Pointer != "" {
		t.Errorf("jq: %+v", got)
	}
	if got := f.pkgs["llama"]; got.Tag != "" || got.Pointer != "nightly-tag.txt" {
		t.Errorf("llama: %+v", got)
	}
	if got := f.pkgs["fzf"]; got.Tag != "" || got.Pointer != "" || got.Tag.String() != "v{version}" {
		t.Errorf("an entry with neither has the defaults: %+v", got)
	}
}

func TestRegistry_SpecFor(t *testing.T) {
	var reg Registry
	reg.Add("jq", RegistryEntry{Source: "github.com/jqlang/jq", Tag: "jq-{version}"})
	reg.Add("jq", RegistryEntry{Source: "gitlab.com/x/jq"})
	reg.Add("llama", RegistryEntry{Source: "github.com/ggml-org/llama.cpp", Pointer: "nightly-tag.txt"})
	reg.Add("llama", RegistryEntry{Source: "github.com/ggml-org/llama.cpp", Tag: "b{version}", Pointer: "other.txt"})

	if got := reg.SpecFor("jq", "github.com/jqlang/jq"); got.Tag != "jq-{version}" {
		t.Errorf("by name and source: %+v", got)
	}
	if got := reg.SpecFor("jq", "gitlab.com/x/jq"); got != (Spec{}) {
		t.Errorf("another source of the name has its own entry: %+v", got)
	}
	if got := reg.SpecFor("jqq", "github.com/jqlang/jq"); got.Tag != "jq-{version}" {
		t.Errorf("by source alone: %+v", got)
	}
	if got := reg.SpecFor("jq", "github.com/other/jq"); got != (Spec{}) {
		t.Errorf("a source the registry does not have gets the defaults: %+v", got)
	}
	if got := reg.SpecFor("llama", "github.com/ggml-org/llama.cpp"); got.Pointer != "nightly-tag.txt" || got.Tag != "b{version}" {
		t.Errorf("the same source twice is one entry, the first's fields kept and the blanks filled: %+v", got)
	}
}

func TestLoadRegistry_MergesPkgAndHostTablesAcrossFiles(t *testing.T) {
	withHome(t)
	base := registryBase(t)
	writeRegistryFile(t, base, "a.toml", pkgBody("a", "github.com/o/a")+"[host.\"h1.example\"]\nprovider = \"gitlab\"\n")
	writeRegistryFile(t, base, "b.toml", pkgBody("b", "h2.example/o/b")+"[host.\"h2.example\"]\nprovider = \"github\"\n")
	writeRegistryFile(t, filepath.Join(base, "sub"), "c.toml", "[host.\"h1.example\"]\nprovider = \"gitlab\"\n")
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Names(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("names = %v", got)
	}
	if reg.Hosts["h1.example"] != "gitlab" || reg.Hosts["h2.example"] != "github" || len(reg.Hosts) != 2 {
		t.Errorf("hosts = %v", reg.Hosts)
	}
	if len(reg.Conflicts) != 0 {
		t.Errorf("hosts two files agree on are not in conflict: %v", reg.Conflicts)
	}
}

// Two files with different providers for one host leave it out of Hosts and name the host, providers and files.
func TestLoadRegistry_HostConflict(t *testing.T) {
	withHome(t)
	base := registryBase(t)
	writeRegistryFile(t, base, "a.toml", "[host.\"h.example\"]\nprovider = \"gitlab\"\n[host.\"ok.example\"]\nprovider = \"gitlab\"\n")
	writeRegistryFile(t, base, "b.toml", "[host.\"h.example\"]\nprovider = \"github\"\n[host.\"ok.example\"]\nprovider = \"gitlab\"\n")
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Hosts["h.example"]; ok {
		t.Error("a conflicted host is still in Hosts")
	}
	if reg.Hosts["ok.example"] != "gitlab" {
		t.Errorf("an agreed host is lost: %v", reg.Hosts)
	}
	c, ok := reg.Conflicts["h.example"]
	if !ok || len(reg.Conflicts) != 1 {
		t.Fatalf("conflicts = %v", reg.Conflicts)
	}
	msg := c.Error()
	for _, want := range []string{"h.example", "gitlab in a.toml", "github in b.toml"} {
		if !strings.Contains(msg, want) {
			t.Errorf("conflict %q lacks %q", msg, want)
		}
	}
}

func TestLoadRegistry_DuplicatePkgs(t *testing.T) {
	withHome(t)
	base := registryBase(t)
	writeRegistryFile(t, base, "a.toml", "[pkg.tool]\nsource = \"github.com/o/tool\"\naliases = [\"t\"]\n")
	writeRegistryFile(t, base, "b.toml", "[pkg.tool]\nsource = \"github.com/o/tool\"\ndescr = \"A tool.\"\naliases = [\"t\", \"tl\"]\n")
	writeRegistryFile(t, base, "c.toml", pkgBody("tool", "git.example.org/o/tool"))
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	got := reg.Pkgs["tool"]
	if len(got) != 2 || got[0].Source != "github.com/o/tool" || got[1].Source != "git.example.org/o/tool" {
		t.Fatalf("entries = %+v, want the identical ones collapsed and the different one kept", got)
	}
	if got[0].Descr != "A tool." || !slices.Equal(got[0].Aliases, []string{"t", "tl"}) {
		t.Errorf("collapsed entry = %+v", got[0])
	}
	if e := reg.EntryFor("tool", "git.example.org/o/tool"); e.Source != "git.example.org/o/tool" {
		t.Errorf("EntryFor = %+v", e)
	}
}

func TestRefreshRegistry_ListsEveryRootTOMLFile(t *testing.T) {
	withHome(t)
	writeConfigTOML(t, &Settings{RegistrySources: []string{"github.com/o/a", "github.com/o/b"}})
	a := pkgBody("pkg1", "github.com/o/pkg1")
	a2 := pkgBody("pkg3", "github.com/o/pkg3")
	b := pkgBody("pkg2", "github.com/o/pkg2")

	gh := fakegh.New(t)
	gh.Files["o/a"] = map[string][]byte{"registry.toml": []byte(a), "more.toml": []byte(a2), "README.md": []byte("hi"), "sub/x.toml": []byte("not at the root")}
	gh.Files["o/b"] = map[string][]byte{"registry.toml": []byte(b)}

	var fetched []string
	var mu sync.Mutex
	results, err := RefreshRegistry(func(source, path string) {
		mu.Lock()
		defer mu.Unlock()
		fetched = append(fetched, source+" "+path)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// sources are fetched concurrently but reported in the configured order
	if len(results) != 2 || results[0].Source != "github.com/o/a" || results[1].Source != "github.com/o/b" {
		t.Fatalf("results = %+v", results)
	}
	for _, r := range results {
		if r.From != "" || r.To == "" {
			t.Errorf("%s went %q → %q, want \"\" → a digest", r.Source, r.From, r.To)
		}
	}
	slices.Sort(fetched)
	want := []string{"github.com/o/a more.toml", "github.com/o/a registry.toml", "github.com/o/b registry.toml"}
	if !slices.Equal(fetched, want) {
		t.Errorf("fetching was told %v, want %v", fetched, want)
	}
	for _, f := range []string{"github.com/o/a/registry.toml", "github.com/o/a/more.toml", "github.com/o/b/registry.toml"} {
		if _, err := os.Stat(filepath.Join(registryBase(t), filepath.FromSlash(f))); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
	for _, f := range []string{"github.com/o/a/README.md", "github.com/o/a/x.toml", "github.com/o/a/sub"} {
		if _, err := os.Stat(filepath.Join(registryBase(t), filepath.FromSlash(f))); err == nil {
			t.Errorf("%s was cached", f)
		}
	}
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Names(); !slices.Equal(got, []string{"pkg1", "pkg2", "pkg3"}) {
		t.Errorf("loaded names = %v", got)
	}
}

// A file whose GitHub hash matches the copy here is not fetched.
func TestRefreshRegistry_ACurrentFileIsNotDownloaded(t *testing.T) {
	withHome(t)
	writeConfigTOML(t, &Settings{RegistrySources: []string{"github.com/o/a"}})
	body := pkgBody("pkg1", "github.com/o/pkg1")
	dir, err := store.RegistryDir("github.com/o/a")
	if err != nil {
		t.Fatal(err)
	}
	writeRegistryFile(t, dir, "registry.toml", body)

	gh := fakegh.New(t)
	gh.Files["o/a"] = map[string][]byte{"registry.toml": []byte(body)}

	results, err := RefreshRegistry(func(source, path string) { t.Errorf("fetched %s %s", source, path) })
	if err != nil {
		t.Fatal(err)
	}
	if r := results[0]; r.From == "" || r.To != r.From {
		t.Errorf("went %q → %q, want a digest twice", r.From, r.To)
	}
}

// A cached file no longer upstream is deleted, and a changed one replaced.
func TestRefreshRegistry_PrunesFilesNoLongerUpstream(t *testing.T) {
	withHome(t)
	writeConfigTOML(t, &Settings{RegistrySources: []string{"github.com/o/a"}})
	dir, err := store.RegistryDir("github.com/o/a")
	if err != nil {
		t.Fatal(err)
	}
	writeRegistryFile(t, dir, "gone.toml", pkgBody("gone", "github.com/o/gone"))
	writeRegistryFile(t, dir, "kept.toml", pkgBody("kept", "github.com/o/kept"))
	writeRegistryFile(t, dir, "changed.toml", pkgBody("old", "github.com/o/old"))
	newBody := pkgBody("new", "github.com/o/new")

	gh := fakegh.New(t)
	gh.Files["o/a"] = map[string][]byte{
		"kept.toml":    []byte(pkgBody("kept", "github.com/o/kept")),
		"changed.toml": []byte(newBody),
	}
	var fetched []string
	results, err := RefreshRegistry(func(_, path string) { fetched = append(fetched, path) })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fetched, []string{"changed.toml"}) {
		t.Errorf("fetched %v, want only the changed file", fetched)
	}
	if results[0].From == results[0].To {
		t.Errorf("the registry changed but its digest did not: %+v", results[0])
	}
	if _, err := os.Stat(filepath.Join(dir, "gone.toml")); err == nil {
		t.Error("gone.toml was not deleted")
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "changed.toml")); string(data) != newBody {
		t.Errorf("changed.toml = %q", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "kept.toml")); err != nil {
		t.Errorf("kept.toml: %v", err)
	}
}

// One bad file fails the source before anything is written or deleted.
func TestRefreshRegistry_AnInvalidFileChangesNothing(t *testing.T) {
	withHome(t)
	writeConfigTOML(t, &Settings{RegistrySources: []string{"github.com/o/a"}})
	dir, err := store.RegistryDir("github.com/o/a")
	if err != nil {
		t.Fatal(err)
	}
	old := pkgBody("old", "github.com/o/old")
	writeRegistryFile(t, dir, "old.toml", old)
	gh := fakegh.New(t)
	gh.Files["o/a"] = map[string][]byte{"good.toml": []byte(pkgBody("good", "github.com/o/good")), "bad.toml": []byte("[pkg.x]\n")}
	results, err := RefreshRegistry(nil)
	if err == nil || results[0].Err == nil {
		t.Fatal("expected the invalid file to fail the source")
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "old.toml")); string(data) != old {
		t.Error("old.toml was deleted or changed")
	}
	if _, err := os.Stat(filepath.Join(dir, "good.toml")); err == nil {
		t.Error("good.toml was written though bad.toml failed")
	}
}

func TestRefreshRegistry_NoTOMLAtTheRootIsAnError(t *testing.T) {
	withHome(t)
	writeConfigTOML(t, &Settings{RegistrySources: []string{"github.com/o/a"}})
	gh := fakegh.New(t)
	gh.Files["o/a"] = map[string][]byte{"README.md": []byte("hi")}
	if _, err := RefreshRegistry(nil); err == nil {
		t.Error("expected an error")
	}
}

func TestRefreshRegistry_PartialFailurePreservesOtherResults(t *testing.T) {
	withHome(t)
	writeConfigTOML(t, &Settings{RegistrySources: []string{"github.com/o/good", "github.com/o/bad"}})

	gh := fakegh.New(t)
	gh.Files["o/good"] = map[string][]byte{"registry.toml": []byte(pkgBody("pkg1", "github.com/o/pkg1"))}

	results, err := RefreshRegistry(nil)
	if err == nil {
		t.Fatal("expected an error since one source failed")
	}
	if len(results) != 2 {
		t.Fatalf("expected both results even with a partial failure, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Errorf("expected source 'good' to succeed, got %v", results[0].Err)
	}
	if results[1].Err == nil {
		t.Error("expected source 'bad' to have an error")
	}
}

func TestSettings_RegistrySources(t *testing.T) {
	withHome(t)
	s, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Sources(); !slices.Equal(got, []string{"github.com/meop/gitbin-config"}) {
		t.Errorf("default sources = %v", got)
	}
	dir, _ := store.Dir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("registry_sources = [\"github.com/o/a\", \"github.com/o/b\"]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	s, err = LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Sources(); !slices.Equal(got, []string{"github.com/o/a", "github.com/o/b"}) {
		t.Errorf("registry_sources = %v", got)
	}
	// the old key is not read, and is said to be unknown, once
	var warning bytes.Buffer
	warnOut = &warning
	t.Cleanup(func() { warnOut = os.Stderr })
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("repo_sources = [\"github.com/o/a\"]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	s, err = LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Sources(); !slices.Equal(got, []string{"github.com/meop/gitbin-config"}) {
		t.Errorf("repo_sources was read: %v", got)
	}
	if _, err := LoadSettings(); err != nil {
		t.Fatal(err)
	}
	if got := warning.String(); strings.Count(got, "repo_sources") != 1 || !strings.Contains(got, filepath.Join(dir, "config.toml")) {
		t.Errorf("want one warning naming the file and the key: %q", got)
	}
}
