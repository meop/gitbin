package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/asset"
	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/shim"
	"github.com/meop/gitbin/internal/store"
)

func newRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove <name> [name...]",
		Aliases: []string{"r", "rm", "rem", "un", "uninstall"},
		Short:   "Remove installed packages",
		Args:    cobra.MinimumNArgs(1),
		RunE:    runRemove,
	}
}

func runRemove(cmd *cobra.Command, args []string) error {
	ci, err := initCommand(context.Background(), cmdOptions{Lock: true, Manifest: true, Registry: true})
	if err != nil {
		return err
	}
	defer ci.close()
	cfg := ci.cfg
	manifest := ci.manifest
	pkgsDir, err := ci.dirs.ExtractsDir()
	if err != nil {
		ui.Fail("%v", err)
		return errSilent
	}

	type uninstallTarget struct {
		key string
		pkg config.PackageEntry
	}

	var hadErrors bool
	var failedItems []ui.Failure
	var targets []uninstallTarget
	for _, arg := range args {
		if isItself(arg) {
			hadErrors = true
			failedItems = append(failedItems, refuseItself("remove", len(args) == 1)...)
			continue
		}
		key := canonicalKey(arg, manifest, ci.registry)
		pkg, ok := manifest.Extracts[key]
		if !ok {
			ui.Out("%s: not installed", arg)
			continue
		}
		targets = append(targets, uninstallTarget{key: key, pkg: pkg})
	}
	if len(targets) == 0 {
		if hadErrors {
			ui.Failures("package", failedItems, args, pkgOf)
			return errSilent
		}
		return nil
	}

	var rows [][]string
	for _, t := range targets {
		baseName, _, _ := config.ParseVersionSuffix(t.key)
		source := manifest.Sources[baseName]
		rows = append(rows, []string{t.key, t.pkg.Version, t.pkg.Pin, source, strings.Join(shownAssets(source, t.pkg), ", ")})
	}
	colors := []func(string) string{nil, colorfn(cfg, "info"), nil, nil, nil}
	if !ui.Gate([]string{"name", "version", "pin", "source", "assets"}, rows, colors, fmt.Sprintf("uninstall %d package(s)", len(targets))) {
		return nil
	}

	successCount := 0
	// Nothing here can be rolled back, so order keeps the state consistent: shims and fonts, then the extract dir, then
	// the manifest entry. A shim that will not delete leaves the package fully described for the retry; dropping the
	// entry would strand the shim as an orphan.
	for _, t := range targets {
		failReason := ""
		for shimName := range t.pkg.AllBins() {
			if err := shim.Remove(shimName); err != nil {
				ui.Fail("%s: %s: could not remove shim: %v", t.key, shimName, err)
				if failReason == "" {
					failReason = fmt.Sprintf("%s: could not remove shim: %v", shimName, err)
				}
			}
		}
		if fontsDir, err := userFontDir(); err == nil {
			for fontName, fontPath := range t.pkg.AllFonts() {
				if err := uninstallFont(fontPath, fontsDir); err != nil {
					ui.Fail("%s: %s: could not remove font: %v", t.key, fontName, err)
					if failReason == "" {
						failReason = fmt.Sprintf("%s: could not remove font: %v", fontName, err)
					}
				}
			}
		}
		if failReason == "" {
			pkgPath := filepath.Join(pkgsDir, t.key)
			if err := os.RemoveAll(pkgPath); err != nil && !os.IsNotExist(err) {
				failReason = fmt.Sprintf("could not remove extract dir: %v", err)
				ui.Fail("%s: %s", t.key, failReason)
			}
		}
		if failReason != "" {
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: t.key, Reason: failReason})
			continue
		}
		baseDir := filepath.Join(pkgsDir, t.key)
		if entries, err := os.ReadDir(baseDir); err == nil && len(entries) == 0 {
			_ = os.Remove(baseDir)
		}
		manifest.RemoveExtract(t.key)
		successCount++
	}

	if successCount > 0 {
		ui.Pass("uninstalled %d package(s)", successCount)
	}
	ui.Failures("package", failedItems, args, pkgOf)

	if err := saveManifest(manifest); err != nil {
		return err
	}

	if hadErrors {
		return errSilent
	}
	return nil
}

// shownAssets are pkg's assets as files rather than templates, by the release's downloads where still there.
func shownAssets(source string, pkg config.PackageEntry) []string {
	var have []string
	tag := pkg.Tag
	if tag == "" {
		tag = pkg.Version
	}
	if dir, err := store.ReleaseDir(source, tag); err == nil {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				have = append(have, e.Name())
			}
		}
	}
	version := pkg.Version
	if pkg.Tag != "" {
		version = config.NormalizeVersion(pkg.Tag)
	}
	out := make([]string, len(pkg.Assets))
	for i, a := range pkg.Assets {
		out[i] = asset.Shown(a, version, have)
	}
	return out
}
