package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/store"
)

func makeFontFile(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("fake font"), 0644); err != nil {
		t.Fatal(err)
	}
	// on windows the font is registered too, which needs a test home standing in for the registry
	if err := registerFont(name, path); err != nil {
		t.Fatal(err)
	}
}

func fontPkg(assetName string, fonts map[string]string) config.PackageEntry {
	return config.PackageEntry{
		Version: "3.3.0",
		Assets:  []string{assetName},
		Font:    fonts,
	}
}

func TestFontInstalled_Present(t *testing.T) {
	withHome(t)
	tmp := t.TempDir()
	makeFontFile(t, tmp, "Hack-Regular.ttf")
	if !fontInstalled("Hack-Regular.ttf", tmp) {
		t.Error("expected true when file exists")
	}
}

func TestFontInstalled_Missing(t *testing.T) {
	tmp := t.TempDir()
	if fontInstalled("Hack-Regular.ttf", tmp) {
		t.Error("expected false when file missing")
	}
}

func TestUninstallFont_RemovesFile(t *testing.T) {
	withHome(t)
	tmp := t.TempDir()
	makeFontFile(t, tmp, "Hack-Regular.ttf")
	if err := uninstallFont("Hack-Regular.ttf", tmp); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fontInstalled("Hack-Regular.ttf", tmp) {
		t.Error("expected font file to be removed")
	}
}

func TestUninstallFont_AlreadyGoneIsNotAnError(t *testing.T) {
	tmp := t.TempDir()
	if err := uninstallFont("Hack-Regular.ttf", tmp); err != nil {
		t.Errorf("expected nil error for an already-missing font, got %v", err)
	}
}

func TestFontInstalled_SubdirKey(t *testing.T) {
	withHome(t)
	tmp := t.TempDir()
	makeFontFile(t, tmp, "Hack-Regular.ttf")
	// fontKey may include a leading subdir; only the base name is checked
	if !fontInstalled("fonts/Hack-Regular.ttf", tmp) {
		t.Error("expected true — only base name should be matched in fontsDir")
	}
}

func TestStaleFontPaths_KeepsReinstalled(t *testing.T) {
	old := map[string]string{
		"hack":  "Hack/Hack-Regular.ttf",
		"hackb": "Hack/Hack-Bold.ttf",
	}
	newPaths := []string{"Hack/Hack-Regular.ttf"}

	stale := staleFontPaths(old, newPaths)

	if len(stale) != 1 || stale[0] != "Hack/Hack-Bold.ttf" {
		t.Errorf("expected only Hack-Bold.ttf to be stale, got %v", stale)
	}
}

func TestStaleFontPaths_MatchesByBaseName(t *testing.T) {
	// The paths share the base name, so the file the install just wrote must be kept.
	old := map[string]string{"hack": "v2/Hack-Regular.ttf"}
	newPaths := []string{"v3/Hack-Regular.ttf"}

	if stale := staleFontPaths(old, newPaths); len(stale) != 0 {
		t.Errorf("expected nothing stale when base names match, got %v", stale)
	}
}

func TestStaleFontPaths_AllRemovedWhenNoneReinstalled(t *testing.T) {
	old := map[string]string{"a": "A.ttf", "b": "B.otf"}

	stale := staleFontPaths(old, nil)

	if len(stale) != 2 {
		t.Errorf("expected both fonts stale, got %v", stale)
	}
}

func TestCleanOrphanedFonts_FontMissing(t *testing.T) {
	home := withHome(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".xdg"))
	setYes(true)
	defer func() { setYes(false) }()

	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "nerd-fonts", "3.3.0", "Hack.zip"), 0755); err != nil {
		t.Fatal(err)
	}
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"nerd-fonts": "github.com/ryanoasis/nerd-fonts"},
		Extracts: map[string]config.PackageEntry{"nerd-fonts": fontPkg("Hack.zip", map[string]string{"hack": "Hack/Hack-Regular.ttf"})},
	}

	if cleaned := cleanOrphanedFonts(manifest, downloadDir); !cleaned {
		t.Error("expected orphaned font to be detected")
	}
	if _, ok := manifest.Extracts["nerd-fonts"]; ok {
		t.Error("manifest entry should have been removed")
	}
	if _, err := os.Lstat(filepath.Join(pkgsDir, "nerd-fonts", "3.3.0")); !os.IsNotExist(err) {
		t.Error("extract dir should have been removed")
	}
}

func TestCleanOrphanedFonts_Healthy(t *testing.T) {
	home := withHome(t)
	// the user font dir is the host's
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".xdg"))
	fontsDir, err := userFontDir()
	if err != nil {
		t.Fatal(err)
	}
	makeFontFile(t, fontsDir, "Hack-Regular.ttf")
	setYes(true)
	defer func() { setYes(false) }()

	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"nerd-fonts": "github.com/ryanoasis/nerd-fonts"},
		Extracts: map[string]config.PackageEntry{"nerd-fonts": fontPkg("Hack.zip", map[string]string{"hack": "Hack/Hack-Regular.ttf"})},
	}

	if cleaned := cleanOrphanedFonts(manifest, downloadDir); cleaned {
		t.Error("installed font should not be flagged as orphaned")
	}
	if _, ok := manifest.Extracts["nerd-fonts"]; !ok {
		t.Error("manifest entry should not have been removed")
	}
}

func TestCleanBrokenInstalls_FontOnly_ExtractPresent(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgsDir, "nerd-fonts", "3.3.0", "Hack.zip"), 0755); err != nil {
		t.Fatal(err)
	}
	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"nerd-fonts": "github.com/ryanoasis/nerd-fonts"},
		Extracts: map[string]config.PackageEntry{"nerd-fonts": fontPkg("Hack.zip", map[string]string{"hack": "Hack/Hack-Regular.ttf"})},
	}

	if cleaned := cleanBrokenInstalls(manifest, downloadDir); cleaned {
		t.Error("font-only package with extract present should not be flagged")
	}
	if _, ok := manifest.Extracts["nerd-fonts"]; !ok {
		t.Error("manifest entry should not have been removed")
	}
}

func TestCleanBrokenInstalls_FontOnly_ExtractMissing(t *testing.T) {
	withHome(t)
	setYes(true)
	defer func() { setYes(false) }()

	downloadDir, err := store.ReleaseBaseDir()
	if err != nil {
		t.Fatal(err)
	}

	manifest := &config.Manifest{
		Sources:  map[string]string{"nerd-fonts": "github.com/ryanoasis/nerd-fonts"},
		Extracts: map[string]config.PackageEntry{"nerd-fonts": fontPkg("Hack.zip", map[string]string{"hack": "Hack/Hack-Regular.ttf"})},
	}

	if cleaned := cleanBrokenInstalls(manifest, downloadDir); !cleaned {
		t.Error("expected broken install to be detected when extract is missing")
	}
	if _, ok := manifest.Extracts["nerd-fonts"]; ok {
		t.Error("manifest entry should have been removed")
	}
}
