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

func withHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("GITBIN_TEST_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "AppData", "Local"))
	// userFontDir prefers XDG_DATA_HOME, so a home-only override would reach the real user's fonts
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, ".local", "share"))
	return tmp
}

func makeBinDir(t *testing.T, files ...string) string {
	t.Helper()
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		// tidy leaves alone a bin that does not look like a shim gitbin stamped
		writeFakeShim(t, filepath.Join(binDir, name))
	}
	return binDir
}

func TestCleanBrokenInstalls_MissingShim(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "fzf", "0.58.0"), 0755); err != nil {
		t.Fatal(err)
	}
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"fzf": "github.com/junegunn/fzf"},
		Extracts: map[string]config.PackageEntry{"fzf": {Version: "0.58.0", Assets: []string{"fzf.tar.gz"}, Bin: map[string]string{"fzf": "fzf"}}},
	}

	cleanBrokenInstalls(manifest, downloadDir)

	if _, ok := manifest.Extracts["fzf"]; ok {
		t.Error("manifest entry was not removed")
	}
	if _, err := os.Lstat(filepath.Join(pkgsDir, "fzf", "0.58.0")); !os.IsNotExist(err) {
		t.Error("extract dir was not removed")
	}
}

func TestCleanBrokenInstalls_MissingExtract(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	binDir := makeBinDir(t, "fzf")
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"fzf": "github.com/junegunn/fzf"},
		Extracts: map[string]config.PackageEntry{"fzf": {Version: "0.58.0", Assets: []string{"fzf.tar.gz"}, Bin: map[string]string{"fzf": "fzf"}}},
	}

	cleanBrokenInstalls(manifest, downloadDir)

	if _, ok := manifest.Extracts["fzf"]; ok {
		t.Error("manifest entry was not removed")
	}
	if _, err := os.Lstat(filepath.Join(binDir, "fzf")); !os.IsNotExist(err) {
		t.Error("shim was not removed")
	}
}

func TestCleanBrokenInstalls_HealthyInstall(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	makeBinDir(t, "fzf")
	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "fzf", "0.58.0"), 0755); err != nil {
		t.Fatal(err)
	}
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"fzf": "github.com/junegunn/fzf"},
		Extracts: map[string]config.PackageEntry{"fzf": {Version: "0.58.0", Assets: []string{"fzf.tar.gz"}, Bin: map[string]string{"fzf": "fzf"}}},
	}

	if cleaned := cleanBrokenInstalls(manifest, downloadDir); cleaned {
		t.Error("should not have reported anything to clean")
	}
	if _, ok := manifest.Extracts["fzf"]; !ok {
		t.Error("manifest entry was incorrectly removed")
	}
}

func TestCleanBrokenInstalls_PartialShim_TrimsOne(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	makeBinDir(t, "uv")
	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "uv", "0.7.0"), 0755); err != nil {
		t.Fatal(err)
	}
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"uv": "github.com/astral-sh/uv"},
		Extracts: map[string]config.PackageEntry{"uv": {Version: "0.7.0", Assets: []string{"uv.tar.gz"}, Bin: map[string]string{"uv": "uv", "uvx": "uvx"}}},
	}

	if cleaned := cleanBrokenInstalls(manifest, downloadDir); !cleaned {
		t.Error("should have reported missing shim")
	}
	entry, ok := manifest.Extracts["uv"]
	if !ok {
		t.Error("manifest entry was removed but should be kept")
	}
	if _, ok := entry.AllBins()["uv"]; !ok {
		t.Errorf("uv should remain in bins, got %v", entry.AllBins())
	}
	if _, ok := entry.AllBins()["uvx"]; ok {
		t.Errorf("uvx should have been trimmed from bins, got %v", entry.AllBins())
	}
	if _, err := os.Lstat(filepath.Join(pkgsDir, "uv", "0.7.0")); err != nil {
		t.Error("extract dir was removed but should have been kept")
	}
}

// A tidy dry run that bails prints ui.PreviewMsg, so it cannot pass for a hang.
func TestCleanBrokenInstalls_DryRun_PrintsMessage(t *testing.T) {
	withHome(t)
	setDryRun(true)
	defer func() { setDryRun(false) }()

	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "fzf", "0.58.0"), 0755); err != nil {
		t.Fatal(err)
	}
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"fzf": "github.com/junegunn/fzf"},
		Extracts: map[string]config.PackageEntry{"fzf": {Version: "0.58.0", Assets: []string{"fzf.tar.gz"}, Bin: map[string]string{"fzf": "fzf"}}},
	}

	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })

	if cleaned := cleanBrokenInstalls(manifest, downloadDir); !cleaned {
		t.Fatal("expected the broken install to be reported")
	}

	out := buf.String()
	if !strings.Contains(out, ui.PreviewMsg) {
		t.Errorf("expected the dry-run closing message, got:\n%s", out)
	}
	if _, ok := manifest.Extracts["fzf"]; !ok {
		t.Error("dry-run should not actually remove the manifest entry")
	}
	if _, err := os.Lstat(filepath.Join(pkgsDir, "fzf", "0.58.0")); err != nil {
		t.Error("dry-run should not actually remove the extract dir")
	}
}

func TestCleanBrokenInstalls_AllShimsMissing_AutoRemovesExtract(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "fzf", "0.58.0"), 0755); err != nil {
		t.Fatal(err)
	}
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"fzf": "github.com/junegunn/fzf"},
		Extracts: map[string]config.PackageEntry{"fzf": {Version: "0.58.0", Assets: []string{"fzf.tar.gz"}, Bin: map[string]string{"fzf": "fzf"}}},
	}

	cleanBrokenInstalls(manifest, downloadDir)

	if _, ok := manifest.Extracts["fzf"]; ok {
		t.Error("manifest entry should have been auto-removed when last shim was trimmed")
	}
	if _, err := os.Lstat(filepath.Join(pkgsDir, "fzf", "0.58.0")); !os.IsNotExist(err) {
		t.Error("extract dir should have been removed when last shim was trimmed")
	}
}

func TestCleanOrphanedBinShims_OrphanedShim(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	binDir := makeBinDir(t, "fzf", "orphan")
	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "fzf", "0.58.0"), 0755); err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"fzf": "github.com/junegunn/fzf"},
		Extracts: map[string]config.PackageEntry{"fzf": {Version: "0.58.0", Assets: []string{"fzf.tar.gz"}, Bin: map[string]string{"fzf": "fzf"}}},
	}

	cleanOrphanedBinShims(manifest)

	if _, err := os.Lstat(filepath.Join(binDir, "fzf")); err != nil {
		t.Error("fzf shim was removed but should have been kept")
	}
	if _, err := os.Lstat(filepath.Join(binDir, "orphan")); !os.IsNotExist(err) {
		t.Error("orphan shim was not removed")
	}
}

func TestCleanOrphanedBinShims_KeepsSelfManaged(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	binDir := makeBinDir(t, exeName("gitbin"), "orphan")

	manifest := &config.Manifest{
		Sources:  map[string]string{},
		Extracts: map[string]config.PackageEntry{},
	}

	cleanOrphanedBinShims(manifest)

	for _, name := range []string{exeName("gitbin")} {
		if _, err := os.Lstat(filepath.Join(binDir, name)); err != nil {
			t.Errorf("%s was removed but should have been kept", name)
		}
	}
	if _, err := os.Lstat(filepath.Join(binDir, "orphan")); !os.IsNotExist(err) {
		t.Error("orphan was not removed")
	}
}

// The removed count is what was removed, not attempted. A non-empty directory fails os.Remove without relying on
// permissions, which differ under root.
func TestCleanOrphanedBinShims_ReportsActualRemovedCount(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	binDir := makeBinDir(t, "orphan-removable")
	stuckDir := filepath.Join(binDir, "orphan-stuck")
	if err := os.MkdirAll(stuckDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stuckDir, "child"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{},
		Extracts: map[string]config.PackageEntry{},
	}

	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })

	cleanOrphanedBinShims(manifest)

	if _, err := os.Lstat(filepath.Join(binDir, "orphan-removable")); !os.IsNotExist(err) {
		t.Error("orphan-removable should have been removed")
	}
	if _, err := os.Lstat(stuckDir); err != nil {
		t.Error("orphan-stuck should still exist — its removal was expected to fail")
	}

	out := buf.String()
	if !strings.Contains(out, "removed 1 orphaned bin(s)") {
		t.Errorf("expected the count to reflect the 1 actual success, not the 2 attempted, got:\n%s", out)
	}
	if strings.Contains(out, "removed 2 orphaned bin(s)") {
		t.Errorf("count should not include the failed removal, got:\n%s", out)
	}
}

func TestCleanOrphanedFonts_AllMissing(t *testing.T) {
	withHome(t)
	t.Setenv("XDG_DATA_HOME", "")
	setYes(true)
	defer func() { setYes(false) }()

	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "nerd-fonts", "3.0.0"), 0755); err != nil {
		t.Fatal(err)
	}
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources: map[string]string{"nerd-fonts": "github.com/ryanoasis/nerd-fonts"},
		Extracts: map[string]config.PackageEntry{"nerd-fonts": {Version: "3.0.0", Assets: []string{"Hack.tar.gz"}, Font: map[string]string{
			"hack-regular": "Hack/Hack-Regular.ttf",
			"hack-bold":    "Hack/Hack-Bold.ttf",
		}}},
	}

	cleaned := cleanOrphanedFonts(manifest, downloadDir)
	if !cleaned {
		t.Fatal("expected orphaned fonts to be found")
	}

	entry, ok := manifest.Extracts["nerd-fonts"]
	if ok && (len(entry.AllFonts()) != 0 || len(entry.AllBins()) != 0) {
		t.Errorf("expected manifest entry to be fully removed, got %+v", entry)
	}
	if _, err := os.Lstat(filepath.Join(pkgsDir, "nerd-fonts", "3.0.0")); !os.IsNotExist(err) {
		t.Error("extract dir was not removed after all fonts cleaned")
	}
}

func TestCleanOrphanedFonts_OneMissingKeepsOther(t *testing.T) {
	withHome(t)
	t.Setenv("XDG_DATA_HOME", "")
	setYes(true)
	defer func() { setYes(false) }()

	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "nerd-fonts", "3.0.0"), 0755); err != nil {
		t.Fatal(err)
	}
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	fontsDir, err := userFontDir()
	if err != nil {
		t.Fatal(err)
	}
	makeFontFile(t, fontsDir, "Hack-Regular.ttf")

	manifest := &config.Manifest{
		Sources: map[string]string{"nerd-fonts": "github.com/ryanoasis/nerd-fonts"},
		Extracts: map[string]config.PackageEntry{"nerd-fonts": {Version: "3.0.0", Assets: []string{"Hack.tar.gz"}, Font: map[string]string{
			"hack-regular": "Hack/Hack-Regular.ttf",
			"hack-bold":    "Hack/Hack-Bold.ttf",
		}}},
	}

	cleaned := cleanOrphanedFonts(manifest, downloadDir)
	if !cleaned {
		t.Fatal("expected orphaned font to be found")
	}

	entry, ok := manifest.Extracts["nerd-fonts"]
	if !ok {
		t.Fatal("manifest entry was fully removed, but hack-regular is still installed")
	}
	if _, hasBold := entry.AllFonts()["hack-bold"]; hasBold {
		t.Error("hack-bold should have been removed from manifest")
	}
	if _, hasRegular := entry.AllFonts()["hack-regular"]; !hasRegular {
		t.Error("hack-regular should remain in manifest")
	}
	if _, err := os.Lstat(filepath.Join(pkgsDir, "nerd-fonts", "3.0.0")); err != nil {
		t.Error("extract dir was removed but should be kept since hack-regular is still installed")
	}
}

func TestCleanOrphanedExtracts_OrphanedExtract(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "orphan", "1.0"), 0755); err != nil {
		t.Fatal(err)
	}

	cleanOrphanedExtracts(&config.Manifest{
		Sources:  map[string]string{},
		Extracts: map[string]config.PackageEntry{},
	})

	if _, err := os.Lstat(filepath.Join(pkgsDir, "orphan")); !os.IsNotExist(err) {
		t.Error("orphan extract dir was not removed")
	}
}

func TestCleanOrphanedExtracts_WhatAnOpLeftStagedOrAside(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	makeBinDir(t, "fzf")
	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"fzf", ".fzf.new", ".fzf.1793253698000000000.old"} {
		if err := os.MkdirAll(filepath.Join(pkgsDir, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"fzf": "github.com/junegunn/fzf"},
		Extracts: map[string]config.PackageEntry{"fzf": {Version: "0.58.0", Assets: []string{"fzf.tar.gz"}, Bin: map[string]string{"fzf": "fzf"}}},
	}

	cleanOrphanedExtracts(manifest)

	entries, err := os.ReadDir(pkgsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "fzf" {
		t.Errorf("extracts left after tidy: %v", entries)
	}
}
