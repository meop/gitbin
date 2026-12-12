package cli

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	golievendored "github.com/meop/golie/vendored"
	"github.com/meop/golie/wedge"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/faketool"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/store"
)

// fakeMallet stages a mallet that records its args beside it and exits 0.
func fakeMallet(t *testing.T) []byte {
	t.Helper()
	shimDir, err := store.ShimDir()
	if err != nil {
		t.Fatal(err)
	}
	return faketool.Write(t, filepath.Join(shimDir, exeName("mallet")), `echo "$@" >> "$(dirname "$0")/mallet-args.txt"`)
}

// serveFakeMallet makes wedge already installed with the fake mallet, so add fetches nothing: on windows the fake is an
// .exe with its script beside it, which a fetch would lose.
func serveFakeMallet(t *testing.T) {
	t.Helper()
	r, err := wedge.Here()
	if err != nil {
		t.Skip(err)
	}
	shimDir, err := store.ShimDir()
	if err != nil {
		t.Fatal(err)
	}
	mallet := exeName("mallet")
	for _, name := range r.Files {
		if name == mallet {
			continue
		}
		if err := os.WriteFile(filepath.Join(shimDir, name), []byte("template\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	fakeMallet(t)
	if err := os.WriteFile(filepath.Join(shimDir, golievendored.VersionFile), []byte("1.0.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	pointWedgeAt(t, faketool.Unreachable(t))
}

func names(assets []provider.Asset) []string {
	out := make([]string, len(assets))
	for i, a := range assets {
		out[i] = a.Name
	}
	return out
}

func TestResolvePriorAssets_CleanCarryOver(t *testing.T) {
	newAssets := []provider.Asset{
		{Name: "foo-2.0-linux.tar.gz", Size: 100},
		{Name: "bar-2.0-linux.tar.gz", Size: 100},
		{Name: "foo-2.0-darwin.tar.gz", Size: 100},
	}
	old := []string{"foo-1.0-linux.tar.gz", "bar-1.0-linux.tar.gz"}
	chosens, clean := resolvePriorAssets(newAssets, old, "2.0")
	if !clean {
		t.Fatalf("expected clean resolution, got clean=false")
	}
	got := names(chosens)
	if len(got) != 2 || got[0] != "foo-2.0-linux.tar.gz" || got[1] != "bar-2.0-linux.tar.gz" {
		t.Errorf("unexpected chosens: %v", got)
	}
}

// A "b<n>" build-number bump carries the selection over.
func TestResolvePriorAssets_BuildNumberBump_CleanCarryOver(t *testing.T) {
	newAssets := []provider.Asset{
		{Name: "llama-b2345-bin-ubuntu-x64.zip", Size: 100},
		{Name: "llama-b2345-bin-macos-arm64.zip", Size: 100},
	}
	old := []string{"llama-b2300-bin-ubuntu-x64.zip"}
	chosens, clean := resolvePriorAssets(newAssets, old, "2345")
	if !clean {
		t.Fatalf("expected clean resolution, got clean=false")
	}
	got := names(chosens)
	if len(got) != 1 || got[0] != "llama-b2345-bin-ubuntu-x64.zip" {
		t.Errorf("unexpected chosens: %v", got)
	}
}

func TestResolvePriorAssets_AmbiguousSplit_NotClean(t *testing.T) {
	// The stored name matches two assets equally (a carryover and a bump to 12.4), so resolution is ambiguous.
	newAssets := []provider.Asset{
		{Name: "tool-cuda-12.4.tar.gz", Size: 100},
		{Name: "tool-cuda-13.3.tar.gz", Size: 100},
	}
	old := []string{"tool-cuda-13.3.tar.gz"}
	if _, clean := resolvePriorAssets(newAssets, old, "12.4"); clean {
		t.Errorf("expected clean=false for ambiguous match")
	}
}

func TestResolvePriorAssets_Collision_NotClean(t *testing.T) {
	newAssets := []provider.Asset{
		{Name: "foo-2.0-linux.tar.gz", Size: 100},
	}
	old := []string{"foo-1.0-linux.tar.gz", "foo-1.0-linux.tar.gz"}
	if _, clean := resolvePriorAssets(newAssets, old, "2.0"); clean {
		t.Errorf("expected clean=false when two stored assets collide on one")
	}
}

func TestResolvePriorAssets_Missing_NotClean(t *testing.T) {
	newAssets := []provider.Asset{
		{Name: "other-2.0-linux.tar.gz", Size: 100},
	}
	old := []string{"foo-1.0-linux.tar.gz"}
	if _, clean := resolvePriorAssets(newAssets, old, "2.0"); clean {
		t.Errorf("expected clean=false when stored asset is gone")
	}
}

// A bump-shaped token whose version is not the release's is not a carryover.
func TestResolvePriorAssets_VersionMismatch_NotClean(t *testing.T) {
	newAssets := []provider.Asset{
		{Name: "bun-v2.3.4.6-bun.tar.gz", Size: 100},
	}
	old := []string{"bun-v1.2.3.4-bun.tar.gz"}
	if _, clean := resolvePriorAssets(newAssets, old, "2.3.4.5"); clean {
		t.Errorf("expected clean=false when the asset's version doesn't match the release's own version")
	}
}

func TestResolvePriorAssets_NoPriorAssets_NotClean(t *testing.T) {
	if _, clean := resolvePriorAssets(nil, nil, ""); clean {
		t.Errorf("expected clean=false with no prior assets")
	}
}

// A release dropping every bin removes the old shim.
func TestSyncBinShims_RemovesStaleWhenAllBinsGone(t *testing.T) {
	withHome(t)
	fakeMallet(t)
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	stalePath := filepath.Join(binDir, "old")
	writeFakeShim(t, stalePath)

	installed, errs := syncBinShims(&journal{}, t.TempDir(), map[string]string{"old": "bin/old"}, nil, false)
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if len(installed) != 0 {
		t.Errorf("expected no installed bins, got %v", installed)
	}
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Errorf("expected stale shim %s to be removed, stat err = %v", stalePath, err)
	}
}

func TestSyncBinShims_RemovesOldAndCreatesNew(t *testing.T) {
	withHome(t)
	fakeMallet(t)
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	stalePath := filepath.Join(binDir, "old")
	writeFakeShim(t, stalePath)

	installed, errs := syncBinShims(&journal{}, t.TempDir(), map[string]string{"old": "bin/old"}, map[string]string{"new": "bin/new"}, false)
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if _, ok := installed["new"]; !ok {
		t.Errorf("expected new to be recorded as installed, got %v", installed)
	}
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Errorf("expected old shim to be removed")
	}
	shimDir, err := store.ShimDir()
	if err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(filepath.Join(shimDir, "mallet-args.txt"))
	if err != nil {
		t.Fatalf("expected mallet to have been invoked: %v", err)
	}
	if !strings.Contains(string(args), "new") {
		t.Errorf("expected mallet args to reference the new shim name: %s", args)
	}
}

// A file gitbin did not stamp stops a shim, the error says how past it, and sync --force is a way past.
func TestSyncBinShims_ForceReplacesAForeignFile(t *testing.T) {
	withHome(t)
	fakeMallet(t)
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	shimDir, err := store.ShimDir()
	if err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(binDir, "tool")
	if err := os.WriteFile(foreign, []byte("somebody else's binary"), 0755); err != nil {
		t.Fatal(err)
	}
	bins := map[string]string{"tool": "bin/tool"}

	installed, errs := syncBinShims(&journal{}, t.TempDir(), nil, bins, false)
	if len(errs) != 1 || !strings.Contains(errs[0].err.Error(), "--force") || len(installed) != 0 {
		t.Fatalf("expected the foreign file to stop the shim and name --force, got %v, %v", installed, errs)
	}
	if _, err := os.Stat(filepath.Join(shimDir, "mallet-args.txt")); !os.IsNotExist(err) {
		t.Fatal("expected mallet not to be run over a foreign file")
	}

	installed, errs = syncBinShims(&journal{}, t.TempDir(), nil, bins, true)
	if len(errs) != 0 || installed["tool"] != "bin/tool" {
		t.Fatalf("expected --force to stamp over the foreign file, got %v, %v", installed, errs)
	}
	if _, err := os.Stat(filepath.Join(shimDir, "mallet-args.txt")); err != nil {
		t.Fatalf("expected mallet to have been run: %v", err)
	}
}

func TestSyncBinShims_FailedCreateNotRecorded(t *testing.T) {
	withHome(t)
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	// No fakeMallet staged, so shim.Create fails.
	installed, errs := syncBinShims(&journal{}, t.TempDir(), map[string]string{"gh": "bin/gh"}, map[string]string{"gh": "bin/gh"}, false)
	if len(errs) == 0 {
		t.Fatal("expected an error when mallet is not staged")
	}
	if _, ok := installed["gh"]; ok {
		t.Errorf("expected a failed create to not be recorded as installed, got %v", installed)
	}
	if _, statErr := os.Stat(filepath.Join(binDir, "gh")); !os.IsNotExist(statErr) {
		t.Errorf("expected no shim file left behind")
	}
}

// A release dropping every font uninstalls the old one.
func TestSyncPkgFonts_UninstallsStaleWhenAllFontsGone(t *testing.T) {
	home := withHome(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))
	fontsDir, err := userFontDir()
	if err != nil {
		t.Fatal(err)
	}
	makeFontFile(t, fontsDir, "Hack-Regular.ttf")

	installed, errs, err := syncPkgFonts(&journal{}, t.TempDir(), "", map[string]string{"hack": "Hack-Regular.ttf"}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(errs) != 0 {
		t.Fatalf("unexpected font errors: %v", errs)
	}
	if len(installed) != 0 {
		t.Errorf("expected no installed fonts, got %v", installed)
	}
	if fontInstalled("Hack-Regular.ttf", fontsDir) {
		t.Errorf("expected stale font to be uninstalled")
	}
}

func TestSyncPkgFonts_NoOpWhenBothEmpty(t *testing.T) {
	withHome(t)
	wantDir, err := userFontDir()
	if err != nil {
		t.Fatal(err)
	}

	_, errs, err := syncPkgFonts(&journal{}, t.TempDir(), "", nil, nil)
	if err != nil || len(errs) != 0 {
		t.Fatalf("expected a clean no-op, got errs=%v err=%v", errs, err)
	}
	if _, statErr := os.Stat(wantDir); !os.IsNotExist(statErr) {
		t.Errorf("expected fonts dir to never be created when both maps are empty")
	}
}

func TestSyncPkgFonts_FailedInstallNotRecorded(t *testing.T) {
	home := withHome(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))

	installed, errs, err := syncPkgFonts(&journal{}, t.TempDir(), "", nil, map[string]string{"missing": "Missing.ttf"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(errs) == 0 {
		t.Fatal("expected an error for a missing source font")
	}
	if _, ok := installed["missing"]; ok {
		t.Errorf("expected the failed font to not be recorded as installed, got %v", installed)
	}
}

func TestAllTargets_AFixedPinHoldsBackASyncNotARenew(t *testing.T) {
	extracts := map[string]config.PackageEntry{
		"fzf":        {Version: "0.60.0"},
		"rg@14":      {Pin: "major", Version: "14.1.0"},
		"bat@0.24.0": {Pin: "fixed", Version: "0.24.0"},
	}
	sync := allTargets(extracts, false)
	if _, ok := sync["bat@0.24.0"]; ok || len(sync) != 2 {
		t.Errorf("sync targets = %v, want fzf and rg@14", slices.Sorted(maps.Keys(sync)))
	}
	if renew := allTargets(extracts, true); len(renew) != 3 {
		t.Errorf("renew targets = %v, want every package", slices.Sorted(maps.Keys(renew)))
	}
}

func TestResolvePriorAssets_TemplatesNameTheNewReleasesAsset(t *testing.T) {
	file := func(ver string) string {
		f, _ := rawTool("tool", ver)
		return f
	}
	assets := []provider.Asset{{Name: file("2.0.0")}, {Name: "tool-2.0.0.tar.gz"}, {Name: "tool-2.0.0-plan9-mips.tar.gz"}}
	tmpl := "tool-{version}-{os}-{arch}"
	if runtime.GOOS == "windows" {
		tmpl += ".exe"
	}
	got, clean := resolvePriorAssets(assets, []string{tmpl}, "2.0.0")
	if !clean || len(got) != 1 || got[0].Name != file("2.0.0") {
		t.Errorf("%v, %v", names(got), clean)
	}
	if _, clean := resolvePriorAssets(assets, []string{tmpl}, "3.0.0"); clean {
		t.Error("an asset of another version is not it")
	}
	if _, clean := resolvePriorAssets(assets, []string{tmpl, tmpl}, "2.0.0"); clean {
		t.Error("two stored assets collapsing onto one are not clean")
	}
	if _, clean := resolvePriorAssets(assets, []string{"tool-{version}.zip"}, "2.0.0"); clean {
		t.Error("a template no asset fits is not clean")
	}
	// a name with no placeholders is found by hint
	if got, clean := resolvePriorAssets([]provider.Asset{{Name: "foo-2.0-linux.tar.gz"}}, []string{"foo-1.0-linux.tar.gz"}, "2.0"); !clean || got[0].Name != "foo-2.0-linux.tar.gz" {
		t.Errorf("%v, %v", names(got), clean)
	}
}

func TestExpandBinKeys(t *testing.T) {
	f, _ := rawTool("tool", "2.0.0")
	pkg := config.PackageEntry{
		Bin:         map[string]string{"tool": "tool-{version}-{os}-{arch}" + exeSuffix(), "tool2": "plain/tool2"},
		BinDeclined: []string{"tool-{version}/bin/other", "gone-{version}"},
	}
	found := []string{f, "plain/tool2", "tool-2.0.0/bin/other"}
	bin, declined := expandBinKeys(pkg, found, "2.0.0")
	if bin["tool"] != f || bin["tool2"] != "plain/tool2" {
		t.Errorf("%v", bin)
	}
	if declined[0] != "tool-2.0.0/bin/other" || declined[1] != "gone-{version}" {
		t.Errorf("a template no executable fits stays, and so leaves the set changed: %v", declined)
	}
}

func exeSuffix() string { return strings.TrimPrefix(exeName("x"), "x") }
