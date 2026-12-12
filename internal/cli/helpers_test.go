package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/meop/gitbin/internal/asset"
	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/fakegitlab"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/golie/ui"
)

func writeSettings(t *testing.T, s *config.Settings) {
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

// fakeAPI needs HOME already isolated (withHome).
func fakeAPI(t *testing.T) *fakegh.Server {
	t.Helper()
	fakeGitLabs.Store(t, fakegitlab.New(t))
	t.Cleanup(func() { fakeGitLabs.Delete(t) })
	return fakegh.New(t)
}

// fakeGitLabs keep any GitLab lookup from reaching the real one.
var fakeGitLabs sync.Map

func fakeGL(t *testing.T) *fakegitlab.Server {
	t.Helper()
	s, ok := fakeGitLabs.Load(t)
	if !ok {
		t.Fatal("fakeGL needs fakeAPI first")
	}
	srv, _ := s.(*fakegitlab.Server)
	return srv
}

func TestReservedShimNames_ExcludesOwner(t *testing.T) {
	manifest := &config.Manifest{
		Extracts: map[string]config.PackageEntry{
			"fzf":    {Bin: map[string]string{"fzf": "fzf"}},
			"uv":     {Bin: map[string]string{"uv": "uv", "uvx": "uvx"}},
			"uv@0.7": {Bin: map[string]string{"uv@0.7": "uv"}},
		},
	}

	reserved := reservedShimNames(manifest, "uv")

	if owner, ok := reserved["fzf"]; !ok || owner != "fzf" {
		t.Errorf("expected fzf reserved by fzf, got %q ok=%v", owner, ok)
	}
	// Both the unversioned and versioned uv entries share the owner "uv" and must be excluded.
	if _, ok := reserved["uv"]; ok {
		t.Error("uv shim should be excluded as it belongs to the owner")
	}
	if _, ok := reserved["uvx"]; ok {
		t.Error("uvx shim should be excluded as it belongs to the owner")
	}
	if _, ok := reserved["uv@0.7"]; ok {
		t.Error("versioned uv shim should be excluded — same owner")
	}
}

func TestReservedFontNames_ExcludesOwner(t *testing.T) {
	manifest := &config.Manifest{
		Extracts: map[string]config.PackageEntry{
			"nerd-fonts":  {Font: map[string]string{"hack": "Hack-Regular.ttf"}},
			"other-fonts": {Font: map[string]string{"mono": "Mono.ttf"}},
		},
	}

	reserved := reservedFontNames(manifest, "nerd-fonts")

	if _, ok := reserved["hack"]; ok {
		t.Error("hack font should be excluded as it belongs to the owner")
	}
	if owner, ok := reserved["mono"]; !ok || owner != "other-fonts" {
		t.Errorf("expected mono reserved by other-fonts, got %q ok=%v", owner, ok)
	}
}

func TestSameKeySetFold_ExactMatch(t *testing.T) {
	recase, ok := sameKeySetFold(
		[]string{"Hack-Regular.ttf", "Hack-Bold.ttf"},
		[]string{"Hack-Bold.ttf", "Hack-Regular.ttf"},
	)
	if !ok {
		t.Fatal("expected match")
	}
	if recase["Hack-Regular.ttf"] != "Hack-Regular.ttf" {
		t.Errorf("expected identity recase, got %q", recase["Hack-Regular.ttf"])
	}
}

func TestSameKeySetFold_CasingOnlyDiff(t *testing.T) {
	recase, ok := sameKeySetFold(
		[]string{"HackNerdFontMono-Regular.ttf"},
		[]string{"HackNerdFontMono-regular.ttf"},
	)
	if !ok {
		t.Fatal("expected a casing-only difference to still match")
	}
	if recase["HackNerdFontMono-regular.ttf"] != "HackNerdFontMono-Regular.ttf" {
		t.Errorf("expected recase to the newly discovered casing, got %q", recase["HackNerdFontMono-regular.ttf"])
	}
}

func TestSameKeySetFold_BinCasingOnlyDiff(t *testing.T) {
	recase, ok := sameKeySetFold(
		[]string{"bin/MyTool"},
		[]string{"bin/mytool"},
	)
	if !ok {
		t.Fatal("expected a casing-only bin rename to still match")
	}
	if recase["bin/mytool"] != "bin/MyTool" {
		t.Errorf("expected recase to the newly discovered casing, got %q", recase["bin/mytool"])
	}
}

func TestSameKeySetFold_ExtensionDiffers(t *testing.T) {
	_, ok := sameKeySetFold(
		[]string{"Hack-Regular.otf"},
		[]string{"Hack-Regular.ttf"},
	)
	if ok {
		t.Error("expected a real extension change to reprompt, not silently match")
	}
}

func TestSameKeySetFold_MembershipDiffers(t *testing.T) {
	_, ok := sameKeySetFold(
		[]string{"Hack-Regular.ttf", "Hack-Italic.ttf"},
		[]string{"Hack-Regular.ttf", "Hack-Bold.ttf"},
	)
	if ok {
		t.Error("expected a changed font set to reprompt")
	}
}

func TestInitCommand_Minimal(t *testing.T) {
	withHome(t)
	writeSettings(t, &config.Settings{})

	ci, err := initCommand(context.Background(), cmdOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if ci.cfg == nil {
		t.Error("cfg is nil")
	}
	if ci.manifest != nil {
		t.Error("manifest should be nil without Manifest option")
	}
	if ci.unlock != nil {
		t.Error("unlock should be nil without Lock option")
	}
}

func TestInitCommand_WithManifest(t *testing.T) {
	withHome(t)
	writeSettings(t, &config.Settings{})
	writeManifest(t, &config.Manifest{
		Sources:  map[string]string{"fzf": "github.com/junegunn/fzf"},
		Extracts: map[string]config.PackageEntry{"fzf": {Version: "0.58.0"}},
	})

	ci, err := initCommand(context.Background(), cmdOptions{Manifest: true})
	if err != nil {
		t.Fatal(err)
	}
	if ci.manifest == nil {
		t.Fatal("manifest is nil")
	}
	if _, ok := ci.manifest.Extracts["fzf"]; !ok {
		t.Error("fzf not in manifest")
	}
}

func TestInitCommand_WithLock(t *testing.T) {
	withHome(t)
	writeSettings(t, &config.Settings{})

	ci, err := initCommand(context.Background(), cmdOptions{Lock: true})
	if err != nil {
		t.Fatal(err)
	}
	if ci.unlock == nil {
		t.Fatal("unlock should be set with Lock option")
	}
	ci.close()
}

func TestInitCommand_EmptyRegistry(t *testing.T) {
	withHome(t)
	writeSettings(t, &config.Settings{})

	ci, err := initCommand(context.Background(), cmdOptions{Registry: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ci.registry.Pkgs) != 0 {
		t.Errorf("a missing registry directory is an empty registry: %v", ci.registry)
	}
}

func TestVerifyDigest_Match(t *testing.T) {
	content := []byte("hello gitbin")
	sum := sha256.Sum256(content)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	f, err := os.CreateTemp(t.TempDir(), "asset-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(content); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := verifyDigest(digest, f.Name()); err != nil {
		t.Errorf("expected no error, got %v", err)
	}
}

func TestVerifyDigest_Mismatch(t *testing.T) {
	digest := "sha256:" + hex.EncodeToString(make([]byte, 32))
	f, err := os.CreateTemp(t.TempDir(), "asset-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("wrong content")); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := verifyDigest(digest, f.Name()); err == nil {
		t.Error("expected mismatch error, got nil")
	}
}

func TestVerifyDigest_BadFormat(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "asset-*")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := verifyDigest("md5:abc123", f.Name()); err == nil {
		t.Error("expected error for unsupported algorithm, got nil")
	}
	if err := verifyDigest("nodivider", f.Name()); err == nil {
		t.Error("expected error for missing colon, got nil")
	}
}

func TestInitCommand_SkipHashCheck_PropagatesFromSettings(t *testing.T) {
	withHome(t)
	writeSettings(t, &config.Settings{SkipHashCheck: true})
	skipHashCheck = false
	defer func() { skipHashCheck = false }()

	_, err := initCommand(context.Background(), cmdOptions{SkipHashCheck: true})
	if err != nil {
		t.Fatal(err)
	}
	if !skipHashCheck {
		t.Error("skipHashCheck should be true when settings say SkipHashCheck")
	}
}

func TestInitCommand_WithDirs(t *testing.T) {
	withHome(t)
	writeSettings(t, &config.Settings{})

	ci, err := initCommand(context.Background(), cmdOptions{Dirs: true})
	if err != nil {
		t.Fatal(err)
	}
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(binDir); os.IsNotExist(err) {
		t.Error("bin dir was not created")
	}
	_ = ci
}

func TestUnwrappedIsTheOneDirAnArchiveWrapsItselfIn(t *testing.T) {
	wrapped := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wrapped, "delish-0.2.0-darwin-aarch64"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := unwrapped(wrapped); got != filepath.Join(wrapped, "delish-0.2.0-darwin-aarch64") {
		t.Errorf("unwrapped = %s", got)
	}
	bare := t.TempDir()
	if err := os.WriteFile(filepath.Join(bare, "fzf"), nil, 0755); err != nil {
		t.Fatal(err)
	}
	if got := unwrapped(bare); got != bare {
		t.Errorf("a lone file was unwrapped: %s", got)
	}
}

func TestOverlayMergesDirsAndLetsTheLaterFileWin(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for path, body := range map[string]string{
		filepath.Join(dst, "bin", "llama"):     "old",
		filepath.Join(dst, "bin", "keep"):      "kept",
		filepath.Join(src, "bin", "llama"):     "new",
		filepath.Join(src, "bin", "cudart.so"): "lib",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := overlay(src, dst); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"llama": "new", "keep": "kept", "cudart.so": "lib"} {
		if got, err := os.ReadFile(filepath.Join(dst, "bin", name)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestExtractOverlay_StagesInTheKeysDirWithNoVersionInTheBinPath(t *testing.T) {
	withHome(t)
	cache := t.TempDir()
	writeTarGzFiles(t, filepath.Join(cache, "tool-1.2.0-linux.tar.gz"), map[string]string{
		"tool-1.2.0-linux/" + exeName("tool"): binaryBody(),
	})
	ex, err := extractOverlay(store.NewLocalDirs(), "tool", "1.2.0", cache, "tool", []provider.Asset{{Name: "tool-1.2.0-linux.tar.gz"}})
	if err != nil {
		t.Fatal(err)
	}
	extracts, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(extracts, "tool")
	if ex.pkgDir != filepath.Join(key, "version") || ex.versionDir != filepath.Join(key, "1.2.0") || ex.stageDir != filepath.Join(key, ".1.2.0.new") {
		t.Errorf("pkgDir %s, versionDir %s, stageDir %s", ex.pkgDir, ex.versionDir, ex.stageDir)
	}
	if keys := binKeys(ex.bins); len(keys) != 1 || keys[0] != exeName("tool") {
		t.Errorf("bin keys = %v", keys)
	}
	if entries, _ := os.ReadDir(ex.stageDir); len(entries) != 1 {
		t.Errorf("the stage holds %v", entries)
	}
}

// binaryBody is a file FindBins takes for a binary of this host's format.
func binaryBody() string {
	switch runtime.GOOS {
	case "windows":
		return "MZ"
	case "darwin":
		return string([]byte{0xce, 0xfa, 0xed, 0xfe})
	}
	return string([]byte{0x7f, 'E', 'L', 'F', 0})
}

func writeTarGzFiles(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []io.Closer{tw, gw, f} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// with nobody to ask, an executable keeps its own name when it is the only one, and several, or a name taken, are errors
func TestSelectAndNameBins_NobodyToAsk(t *testing.T) {
	ui.SetNonInteractive(true)
	t.Cleanup(func() { ui.SetNonInteractive(false) })
	one := []asset.BinCandidate{{BinName: "jq-linux-amd64"}}
	bin, _, _, err := selectAndNameBins(one, "jq", "jq", false, map[string]string{})
	if err != nil || bin["jq-linux-amd64"] != "jq-linux-amd64" {
		t.Errorf("the only executable proceeds under its own name: %v, %v", bin, err)
	}
	if _, _, _, err := selectAndNameBins(one, "jq", "jq", false, map[string]string{"jq-linux-amd64": "other"}); err == nil {
		t.Error("the executable's name is another's")
	}
	bins := []asset.BinCandidate{{BinName: "uv"}, {BinName: "uvx"}}
	_, _, _, err = selectAndNameBins(bins, "uv", "uv", false, map[string]string{})
	if err == nil || !strings.Contains(err.Error(), "uv: several executables fit") || !strings.Contains(err.Error(), "uv, uvx") {
		t.Errorf("several executables are a choice, named, even when they start with the package's: %v", err)
	}
}

// --yes answers confirmations only: with a terminal, the executables to take are still asked
func TestSelectAndNameBins_YesStillAsksWhichExecutables(t *testing.T) {
	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })
	ui.SetNonInteractive(false)
	setYes(true)
	t.Cleanup(func() { setYes(false) })
	ui.SetInput(strings.NewReader("2\n\n\n"))

	bins := []asset.BinCandidate{{BinName: "uv"}, {BinName: "uvx"}, {BinName: "other"}}
	bin, _, _, err := selectAndNameBins(bins, "uv", "uv", false, map[string]string{})
	if err != nil || len(bin) != 1 || bin["uvx"] != "uvx" {
		t.Errorf("the one the user picked: %v, %v\n%s", bin, err, buf.String())
	}
	if !strings.Contains(buf.String(), "choose bin(s)") {
		t.Errorf("the picker was shown:\n%s", buf.String())
	}
}

// failures come in the order the packages were typed, a pinned key by its package
func TestFailures_KeepTypedOrder(t *testing.T) {
	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })

	args := []string{"yq", "codex", "jq"}
	items := []ui.Failure{{Name: "codex"}, {Name: "jq@1.7"}, {Name: "yq"}, {Name: "other"}}
	ui.Failures("package", items, args, pkgOf)

	var got []string
	for _, line := range strings.Split(buf.String(), "\n")[4:] {
		if f := strings.Fields(line); len(f) > 0 {
			got = append(got, f[0])
		}
	}
	if want := []string{"yq", "codex", "jq@1.7", "other"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v\n%s", got, want, buf.String())
	}
}
