package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/golie/ui"
)

func writeRegistryTOML(t *testing.T, content string) {
	t.Helper()
	base, err := store.RegistryBaseDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "test")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "registry.toml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

const aliasedRegistry = `
[pkg.rg]
source = "github.com/BurntSushi/ripgrep"
descr = "Line-oriented regex search tool."
aliases = ["ripgrep"]

[pkg.fzf]
source = "github.com/junegunn/fzf"
descr = "Command-line fuzzy finder."
`

// find matches a term starting a word of a name, alias, owner/repo or description, and shows the aliases.
func TestRunFind_WordStart(t *testing.T) {
	withHome(t)
	writeSettings(t, &config.Settings{})
	writeRegistryTOML(t, aliasedRegistry)
	ui.SetNonInteractive(true)
	t.Cleanup(func() { ui.SetNonInteractive(false) })

	find := func(term string) string {
		var buf bytes.Buffer
		ui.SetOutput(&buf)
		defer ui.SetOutput(os.Stdout)
		if err := runFind(nil, []string{term}); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}

	for _, term := range []string{"rg", "rip", "ripgrep", "burnt", "regex"} {
		out := find(term)
		if !strings.Contains(out, "github.com/BurntSushi/ripgrep") || strings.Contains(out, "junegunn") {
			t.Errorf("find %q should list rg alone:\n%s", term, out)
		}
		if !strings.Contains(out, "aliases") {
			t.Errorf("find %q should show the aliases column:\n%s", term, out)
		}
	}
	// the end of a word is not its start
	for _, term := range []string{"grep", "finder.x", "zf"} {
		out := find(term)
		if !strings.Contains(out, "no registry packages matching") {
			t.Errorf("find %q should match nothing:\n%s", term, out)
		}
	}
}

// remove takes a name or alias whole, never the start of either.
func TestRunRemove_ByAlias(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()
	writeRegistryTOML(t, aliasedRegistry)
	manifest := func() *config.Manifest {
		return &config.Manifest{
			Sources:  map[string]string{"rg": "github.com/BurntSushi/ripgrep"},
			Extracts: map[string]config.PackageEntry{"rg": {Version: "14.1.0"}},
		}
	}

	writeManifest(t, manifest())
	if err := runRemove(nil, []string{"rip"}); err != nil {
		t.Fatal(err)
	}
	m, err := config.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Extracts["rg"]; !ok {
		t.Fatal("part of an alias must not remove the package")
	}

	if err := runRemove(nil, []string{"ripgrep"}); err != nil {
		t.Fatal(err)
	}
	m, err = config.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Extracts["rg"]; ok {
		t.Fatal("an alias should remove the package it names")
	}
}

// list reads, so the start of a word of an alias is enough.
func TestRunList_ByAliasWordStart(t *testing.T) {
	withHome(t)
	writeSettings(t, &config.Settings{})
	writeRegistryTOML(t, aliasedRegistry)
	writeManifest(t, &config.Manifest{
		Sources: map[string]string{
			"fzf": "github.com/junegunn/fzf",
			"rg":  "github.com/BurntSushi/ripgrep",
		},
		Extracts: map[string]config.PackageEntry{
			"fzf": {Version: "0.58.0", Pin: "latest", Assets: []string{"fzf.tar.gz"}, Bin: map[string]string{"fzf": "fzf"}},
			"rg":  {Version: "14.1.0", Pin: "latest", Assets: []string{"rg.tar.gz"}, Bin: map[string]string{"rg": "rg"}},
		},
	})
	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })

	if err := runList(nil, []string{"rip"}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "14.1.0") || strings.Contains(out, "0.58.0") {
		t.Errorf("list rip should show rg alone:\n%s", out)
	}
}
