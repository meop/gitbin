package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/golie/pointer"
)

func TestJournal_RollbackReversesNewestFirst(t *testing.T) {
	var order []string
	jrn := &journal{}
	jrn.Did("first", func() error { order = append(order, "first"); return nil })
	jrn.Did("second", func() error { order = append(order, "second"); return nil })
	jrn.Did("third", func() error { order = append(order, "third"); return nil })

	if errs := jrn.Rollback(); len(errs) != 0 {
		t.Fatalf("unexpected rollback errors: %v", errs)
	}
	if strings.Join(order, ",") != "third,second,first" {
		t.Errorf("expected newest-first undo order, got %v", order)
	}
	if errs := jrn.Rollback(); len(errs) != 0 || len(order) != 3 {
		t.Errorf("expected a rolled-back journal to be spent, got %v after %v", order, errs)
	}
}

// The step that resists undoing is usually the locked file that failed the op, and stopping there would strand every
// earlier step.
func TestJournal_RollbackContinuesPastAFailingUndo(t *testing.T) {
	undone := 0
	jrn := &journal{}
	jrn.Did("earlier", func() error { undone++; return nil })
	jrn.Did("locked", func() error { return errors.New("file in use") })

	errs := jrn.Rollback()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "locked: file in use") {
		t.Fatalf("expected the failing step named in one error, got %v", errs)
	}
	if undone != 1 {
		t.Errorf("expected the earlier step to still be undone, undone = %d", undone)
	}
}

func TestJournal_DidDropsNilUndo(t *testing.T) {
	jrn := &journal{}
	jrn.Did("nothing to reverse", nil)
	if jrn.Len() != 0 {
		t.Errorf("expected a nil undo to record no step, got %d", jrn.Len())
	}
}

func TestOldRoot_IsTheVersionFilesTarget(t *testing.T) {
	keyDir := t.TempDir()
	if got := oldRoot(keyDir); got != "" {
		t.Errorf("before a first install: %s", got)
	}
	linked := filepath.Join(keyDir, "1.0.0+1")
	if err := os.MkdirAll(linked, 0755); err != nil {
		t.Fatal(err)
	}
	if err := pointer.Point(filepath.Join(keyDir, "version"), linked); err != nil {
		t.Fatal(err)
	}
	if got := oldRoot(keyDir); got != linked {
		t.Errorf("an install with a version file: %s", got)
	}
}

func TestInstallVersion_RollbackPutsTheVersionFileBackAndRemovesTheNewVersion(t *testing.T) {
	keyDir := t.TempDir()
	old := filepath.Join(keyDir, "1.0.0")
	if err := os.MkdirAll(old, 0755); err != nil {
		t.Fatal(err)
	}
	vfile := filepath.Join(keyDir, "version")
	if err := pointer.Point(vfile, old); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(keyDir, ".2.0.0.new")
	if err := os.MkdirAll(stage, 0755); err != nil {
		t.Fatal(err)
	}

	jrn := &journal{}
	if _, err := installVersion(jrn, extractResult{pkgDir: vfile, stageDir: stage, versionDir: filepath.Join(keyDir, "2.0.0")}, "2.0.0"); err != nil {
		t.Fatal(err)
	}
	if got, _ := pointer.Target(vfile); got != filepath.Join(keyDir, "2.0.0") {
		t.Fatalf("version -> %s after the install", got)
	}
	if errs := jrn.Rollback(); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got, _ := pointer.Target(vfile); got != old {
		t.Errorf("version -> %s after the rollback", got)
	}
	if _, err := os.Stat(filepath.Join(keyDir, "2.0.0")); !os.IsNotExist(err) {
		t.Error("the new version survived the rollback")
	}
}

func TestPrune_KeepsOnlyTheVersionFileAndItsVersion(t *testing.T) {
	keyDir := t.TempDir()
	for _, p := range []string{"1.0.0/tool", "2.0.0/tool", "1.9.0-ripgrep/rg", "loose-binary"} {
		path := filepath.Join(keyDir, p)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := pointer.Point(filepath.Join(keyDir, "version"), filepath.Join(keyDir, "2.0.0")); err != nil {
		t.Fatal(err)
	}
	prune("tool", keyDir)
	entries, err := os.ReadDir(keyDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "2.0.0,version" {
		t.Errorf("after prune: %v", names)
	}
}

func TestShimUndo_RestampsAtWhatTheShimRanBefore(t *testing.T) {
	withHome(t)
	fakeMallet(t)
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	extracts, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	before := filepath.Join(extracts, "pwsh", "1.0.0", "pwsh")
	shimPath := filepath.Join(binDir, exeName("pwsh"))
	if err := os.WriteFile(shimPath, stampedBody(before), 0755); err != nil {
		t.Fatal(err)
	}

	undo := shimUndo(exeName("pwsh"))
	if err := os.WriteFile(shimPath, stampedBody(filepath.Join(extracts, "pwsh", "pwsh")), 0755); err != nil {
		t.Fatal(err)
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}

	shimDir, err := store.ShimDir()
	if err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(filepath.Join(shimDir, "mallet-args.txt"))
	if err != nil {
		t.Fatalf("expected mallet to have been invoked: %v", err)
	}
	if !strings.Contains(string(args), before) {
		t.Errorf("expected the shim restamped at %s, got %s", before, args)
	}
}

func TestShimUndo_RemovesShimTheOpCreated(t *testing.T) {
	withHome(t)
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	undo := shimUndo(exeName("fzf"))
	created := filepath.Join(binDir, exeName("fzf"))
	writeFakeShim(t, created)

	if err := undo(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Errorf("expected a shim with no prior version to be removed, stat err = %v", err)
	}
}

// The new release keeps the font's file name, so reinstalling from the old extract dir is the whole undo.
func TestFontUndo_ReinstallsOverwrittenFont(t *testing.T) {
	home := withHome(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))
	fontsDir := filepath.Join(home, "xdg-data", "fonts")
	makeFontFile(t, fontsDir, "Hack-Regular.ttf")

	oldPkgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(oldPkgDir, "Hack-Regular.ttf"), []byte("old font"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := fontUndo("Hack-Regular.ttf", "Hack-Regular.ttf", oldPkgDir, fontsDir)(); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(fontsDir, "Hack-Regular.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "old font" {
		t.Errorf("expected the old font restored, got %q", body)
	}
}

// The new release renamed the file, so the new copy has to go before the old one comes back.
func TestFontUndo_RemovesRenamedFontBeforeRestoring(t *testing.T) {
	home := withHome(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))
	fontsDir := filepath.Join(home, "xdg-data", "fonts")
	makeFontFile(t, fontsDir, "Hack-Regular.ttf")

	oldPkgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(oldPkgDir, "Hack-Regular.ttf"), []byte("old font"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := fontUndo("HackNerdFont-Regular.ttf", "Hack-Regular.ttf", oldPkgDir, fontsDir)(); err != nil {
		t.Fatal(err)
	}
	if fontInstalled("HackNerdFont-Regular.ttf", fontsDir) {
		t.Error("expected the renamed font the op installed to be removed")
	}
	if !fontInstalled("Hack-Regular.ttf", fontsDir) {
		t.Error("expected the old font to be restored")
	}
}

// A shim that could not be restamped (a running program holds it) must be put back before the caller declines to
// write the manifest entry.
func TestSyncBinShims_RollbackRestoresShimAfterFailedCreate(t *testing.T) {
	withHome(t)
	extracts, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	oldPkgDir := filepath.Join(extracts, "pwsh", "7.5.0")
	if err := os.WriteFile(filepath.Join(binDir, exeName("pwsh")), stampedBody(filepath.Join(oldPkgDir, "pwsh")), 0755); err != nil {
		t.Fatal(err)
	}

	// No fakeMallet staged yet, so shim.Create fails the way a locked target does.
	jrn := &journal{}
	name := exeName("pwsh")
	installed, errs := syncBinShims(jrn, filepath.Join(extracts, "pwsh"),
		map[string]string{name: "pwsh"}, map[string]string{name: "pwsh"}, false)
	if len(errs) == 0 {
		t.Fatal("expected the create to fail with no mallet staged")
	}
	if _, ok := installed[name]; ok {
		t.Errorf("expected a failed create to not be recorded as installed, got %v", installed)
	}

	fakeMallet(t)
	if rbErrs := jrn.Rollback(); len(rbErrs) != 0 {
		t.Fatalf("unexpected rollback errors: %v", rbErrs)
	}
	shimDir, err := store.ShimDir()
	if err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(filepath.Join(shimDir, "mallet-args.txt"))
	if err != nil {
		t.Fatalf("expected the shim to be restamped on rollback: %v", err)
	}
	if !strings.Contains(string(args), filepath.Join(oldPkgDir, "pwsh")) {
		t.Errorf("expected restamp against the old extract dir, got %s", args)
	}
}

// A package whose second shim fails leaves nothing of its first, since no manifest entry will remember it.
func TestApplyShimPlan_RollbackRemovesShimsFromAFailedAdd(t *testing.T) {
	withHome(t)
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	p := shimPlan{
		jobName: "ripgrep",
		pkgDir:  t.TempDir(),
		bin:     map[string]string{"rg": "rg"},
	}
	jrn := &journal{}
	noFontDir := func() (string, error) { return "", nil }
	noFontInstall := func(_, _ string) error { return nil }
	create := func(shimName, _, _, _ string, _ bool) error {
		writeFakeShim(t, filepath.Join(binDir, shimName))
		return nil
	}
	if _, _, failed, _ := applyShimPlan(p, false, jrn, config.PackageEntry{}, "", create, noFontDir, noFontInstall); failed {
		t.Fatal("expected the plan to apply cleanly")
	}
	if _, err := os.Stat(filepath.Join(binDir, "rg")); err != nil {
		t.Fatalf("expected the shim to exist before rollback: %v", err)
	}

	if errs := jrn.Rollback(); len(errs) != 0 {
		t.Fatalf("unexpected rollback errors: %v", errs)
	}
	if _, err := os.Stat(filepath.Join(binDir, "rg")); !os.IsNotExist(err) {
		t.Errorf("expected the shim to be removed on rollback, stat err = %v", err)
	}
}
