package cli

import (
	"errors"
	"path/filepath"

	gjournal "github.com/meop/golie/journal"
	"github.com/meop/golie/layout"
	"github.com/meop/golie/pointer"
	"github.com/meop/golie/tidy"
	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/shim"
)

// The manifest is the commit point of every mutating op; a package that fails short of it is rolled back to what the
// manifest still describes.
type journal = gjournal.Journal

func placeIn(stage, dir string) (placed string, undo func() error, err error) {
	return gjournal.Place(stage, dir)
}

func pointVersion(file, dir string) (undo func() error, err error) {
	return gjournal.Point(file, dir)
}

// oldRoot is the version file's target, or "" before a first install.
func oldRoot(keyDir string) string {
	target, _ := pointer.Target(filepath.Join(keyDir, layout.VersionFile))
	return target
}

func installVersion(jrn *journal, ex extractResult, version string) (string, error) {
	placed, undo, err := placeIn(ex.stageDir, ex.versionDir)
	if err != nil {
		return "", err
	}
	jrn.Did("extract "+version, undo)
	undo, err = pointVersion(ex.pkgDir, placed)
	if err != nil {
		return "", err
	}
	jrn.Did("version file "+version, undo)
	return placed, nil
}

// A version a running program was started from is kept, which is not a failure.
func prune(name, keyDir string) {
	for _, st := range tidy.PruneInstall(keyDir) {
		if inUse, ok := errors.AsType[tidy.InUse](st.Err); ok {
			ui.Out("%s: kept %s, which %s runs from: tidy removes it once that stops", name, filepath.Base(st.Path), filepath.Base(inUse.Program))
			continue
		}
		ui.Warn("%s: could not remove %s, left for tidy: %v", name, filepath.Base(st.Path), st.Err)
	}
}

func shimUndo(shimName string) func() error {
	s, err := shim.Stamper()
	if err != nil {
		return func() error { return err }
	}
	return gjournal.ShimUndo(s, shimName)
}

// Fonts are keyed by base name: an unchanged name was overwritten, so reinstalling is the whole undo, while a renamed
// one must go before the old comes back.
func fontUndo(newFontPath, oldFontPath, oldPkgDir, fontsDir string) func() error {
	return func() error {
		if newFontPath != "" && filepath.Base(newFontPath) != filepath.Base(oldFontPath) {
			if err := uninstallFont(newFontPath, fontsDir); err != nil {
				return err
			}
		}
		if oldFontPath == "" {
			return nil
		}
		return installFont(filepath.Join(oldPkgDir, filepath.FromSlash(oldFontPath)), fontsDir)
	}
}
