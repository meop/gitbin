package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/meop/gitbin/internal/store"
)

func withHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GITBIN_TEST_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "AppData", "Local"))
	return dir
}

func writeConfigTOML(t *testing.T, s *Settings) {
	t.Helper()
	dir, err := store.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data, err := toml.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestParseVersionSuffix(t *testing.T) {
	cases := []struct {
		input   string
		name    string
		version string
		pinned  bool
	}{
		{"fzf", "fzf", "", false},
		{"fzf@0.70", "fzf", "0.70", true},
		{"fzf@v0.70.0", "fzf", "v0.70.0", true},
	}
	for _, c := range cases {
		name, ver, pinned := ParseVersionSuffix(c.input)
		if name != c.name || ver != c.version || pinned != c.pinned {
			t.Errorf("ParseVersionSuffix(%q) = (%q, %q, %v), want (%q, %q, %v)",
				c.input, name, ver, pinned, c.name, c.version, c.pinned)
		}
	}
}

func TestValidateName(t *testing.T) {
	valid := []string{"fzf", "gh", "ripgrep", "my-tool", "tool123"}
	invalid := []string{"cli/cli", "github.com/cli/cli", "a b", "", "owner/repo"}

	for _, n := range valid {
		if err := ValidateName(n); err != nil {
			t.Errorf("ValidateName(%q) unexpected error: %v", n, err)
		}
	}
	for _, n := range invalid {
		if err := ValidateName(n); err == nil {
			t.Errorf("ValidateName(%q) expected error, got nil", n)
		}
	}
}

func TestLookupSources_ManifestBuiltinsAndRegistry(t *testing.T) {
	m := &Manifest{
		Sources: map[string]string{
			"bat": "github.com/sharkdp/bat",
		},
		Extracts: map[string]PackageEntry{},
	}
	var reg Registry
	reg.Add("fzf", RegistryEntry{Source: "github.com/junegunn/fzf"})
	reg.Add("rg", RegistryEntry{Source: "github.com/BurntSushi/ripgrep"})
	reg.Add("two", RegistryEntry{Source: "github.com/a/two"})
	reg.Add("two", RegistryEntry{Source: "git.example.org/b/two"})
	reg.Add("two", RegistryEntry{Source: "github.com/a/two", Descr: "the same again"})

	cases := []struct {
		name string
		want []string
	}{
		// from what is installed
		{"bat", []string{"github.com/sharkdp/bat"}},
		// from the registry
		{"fzf", []string{"github.com/junegunn/fzf"}},
		{"rg", []string{"github.com/BurntSushi/ripgrep"}},
		// from the built-in names
		{"gh", []string{"github.com/cli/cli"}},
		// a bare name nobody holds has no host lookup to fall back to
		{"unknowntool", nil},
		// a name two files give with different sources has both, once each
		{"two", []string{"github.com/a/two", "git.example.org/b/two"}},
	}
	for _, c := range cases {
		if got := LookupSources(c.name, m, reg); !slices.Equal(got, c.want) {
			t.Errorf("LookupSources(%q) = %q; want %q", c.name, got, c.want)
		}
	}
}

func TestFindBySource(t *testing.T) {
	m := &Manifest{
		Sources: map[string]string{
			"gh":  "github.com/cli/cli",
			"fzf": "github.com/junegunn/fzf",
		},
		Extracts: map[string]PackageEntry{},
	}

	key, found := m.FindBySource("github.com/cli/cli")
	if !found || key != "gh" {
		t.Errorf("FindBySource(cli/cli) = (%q, %v), want (\"gh\", true)", key, found)
	}

	_, found = m.FindBySource("github.com/nobody/nothere")
	if found {
		t.Error("FindBySource(nothere) should not be found")
	}
}

func TestCanonicalName(t *testing.T) {
	m := &Manifest{Sources: map[string]string{"bat": "github.com/sharkdp/bat"}}
	var reg Registry
	reg.Add("rg", RegistryEntry{Source: "github.com/BurntSushi/ripgrep", Aliases: []string{"ripgrep"}})
	reg.Add("btm", RegistryEntry{Source: "github.com/ClementTsang/bottom", Aliases: []string{"bottom"}})
	reg.Add("other", RegistryEntry{Source: "github.com/x/other", Aliases: []string{"bottom", "rg"}})
	cases := []struct{ typed, want string }{
		// a key is itself, whether the manifest, the builtins or the registry holds it
		{"bat", "bat"},
		{"gh", "gh"},
		{"rg", "rg"},
		// an alias is another way to say a key, case aside
		{"ripgrep", "rg"},
		{"RipGrep", "rg"},
		{"RG", "rg"},
		// a key wins over an alias of the same spelling; of two entries claiming an alias, the first sorted does
		{"bottom", "btm"},
		// part of a name is not a name, and neither is a second spelling of one
		{"rip", "rip"},
		{"rip-grep", "rip-grep"},
		{"nosuch", "nosuch"},
	}
	for _, c := range cases {
		if got := CanonicalName(c.typed, m, reg); got != c.want {
			t.Errorf("CanonicalName(%q) = %q, want %q", c.typed, got, c.want)
		}
	}
	if got := CanonicalName("ripgrep", nil, Registry{}); got != "ripgrep" {
		t.Errorf("with no registry a name is itself: got %q", got)
	}
}
