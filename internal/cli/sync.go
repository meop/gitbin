package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/asset"
	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/shim"
)

func newSyncCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "sync [name...]",
		Aliases: []string{"s", "sy", "up", "upd", "update"},
		Short:   "Sync packages to their latest releases",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSync(cmd, args, false)
		},
	}
	addSkipHashCheckFlag(cmd)
	addForceFlag(cmd)
	return cmd
}

// renew is sync aimed at the release each package already has, with the choices made at add carried over. a pin holds
// back a sync, not a renew
func newRenewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "renew [name...]",
		Aliases: []string{"ren"},
		Short:   "Renew packages: a fresh copy of the release each already has",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSync(cmd, args, true)
		},
	}
	addSkipHashCheckFlag(cmd)
	addForceFlag(cmd)
	return cmd
}

func allTargets(extracts map[string]config.PackageEntry, renew bool) map[string]config.PackageEntry {
	targets := map[string]config.PackageEntry{}
	for k, p := range extracts {
		if renew || p.Pin != "fixed" {
			targets[k] = p
		}
	}
	return targets
}

func runSync(cmd *cobra.Command, args []string, renew bool) error {
	op := "sync"
	if renew {
		op = "renew"
	}
	force, _ := cmd.Flags().GetBool("force")
	ctx := cmd.Context()
	ci, err := initCommand(ctx, cmdOptions{Lock: true, Manifest: true, GH: true, Shim: true, Registry: true, SkipHashCheck: true})
	if err != nil {
		return err
	}
	defer ci.close()
	cfg := ci.cfg
	manifest := ci.manifest
	client := ci.client
	dirs := ci.dirs

	var hadErrors bool
	var failedItems []ui.Failure
	targets := map[string]config.PackageEntry{}
	if len(args) == 0 {
		targets = allTargets(manifest.Extracts, renew)
	} else {
		for _, name := range args {
			if isItself(name) {
				hadErrors = true
				failedItems = append(failedItems, refuseItself(op, len(args) == 1)...)
				continue
			}
			matched := filterExtracts(manifest.Extracts, []string{canonicalKey(name, manifest, ci.registry)})
			if len(matched) == 0 {
				ui.Out("%s: not installed", name)
				continue
			}
			for key, p := range matched {
				if p.Pin == "fixed" && !renew {
					ui.Out("%s: fixed at %s, skipping", key, p.Version)
					continue
				}
				targets[key] = p
			}
		}
	}
	if len(targets) == 0 {
		if hadErrors {
			ui.Failures("package", failedItems, args, pkgOf)
			return errSilent
		}
		return nil
	}

	keyToSource := make(map[string]string, len(targets))
	for key := range targets {
		pkgName, _, _ := config.ParseVersionSuffix(key)
		keyToSource[key] = manifest.Sources[pkgName]
	}
	items := buildBatchItems(targets, manifest.Sources, ci.registry)

	var batchResults []provider.BatchResult
	if renew {
		for key, p := range targets {
			batchResults = append(batchResults, provider.BatchResult{Key: key, LatestTag: p.Tag})
		}
	} else {
		batchResults = client.BatchLatestVersions(ctx, items, cfg.CacheTTL)
	}

	type syncJob struct {
		key     string
		source  string
		pkg     config.PackageEntry
		release provider.Release
		chosens []provider.Asset
	}

	type syncTaskResult struct {
		r syncJob
		extractResult
	}

	// Phase 1 needs only the batched version check, so the gate and its confirm come before any release fetch or prompt.
	type outdatedPkg struct {
		key       string
		source    string
		pkg       config.PackageEntry
		latestTag string
	}
	var outdated []outdatedPkg
	checked := 0
	skipped := 0

	for _, res := range batchResults {
		if res.Err != nil {
			if provider.IsRateLimited(res.Err) {
				skipped++
				printRateLimited(res.Key)
				continue
			}
			ui.Fail("%s: %v", res.Key, res.Err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: res.Key, Reason: res.Err.Error()})
			continue
		}
		checked++
		pkg := targets[res.Key]
		latest := config.NormalizeVersion(res.LatestTag)
		if !renew && config.CompareVersions(latest, pkg.Version) <= 0 {
			continue
		}
		outdated = append(outdated, outdatedPkg{key: res.Key, source: keyToSource[res.Key], pkg: pkg, latestTag: res.LatestTag})
	}

	if skipped > 0 {
		printRateLimitSummary(checked, len(items), skipped)
	}

	if len(outdated) == 0 {
		if skipped == 0 && !renew {
			ui.Out(msgAllUpToDate)
		}
		if hadErrors {
			ui.Failures("package", failedItems, args, pkgOf)
			return errSilent
		}
		return nil
	}

	slices.SortFunc(outdated, func(a, b outdatedPkg) int { return strings.Compare(a.key, b.key) })

	if renew {
		gateRows := make([][]string, 0, len(outdated))
		for _, o := range outdated {
			gateRows = append(gateRows, []string{o.key, o.pkg.Version, o.pkg.Pin, o.source})
		}
		if !ui.Gate([]string{"name", "version", "pin", "source"}, gateRows, nil, fmt.Sprintf("renew %d package(s)", len(outdated))) {
			return nil
		}
	} else {
		updateColors := []func(string) string{nil, colorfn(cfg, "old"), colorfn(cfg, "new"), nil, nil}
		gateRows := make([][]string, 0, len(outdated))
		for _, o := range outdated {
			gateRows = append(gateRows, []string{o.key, o.pkg.Version, config.NormalizeVersion(o.latestTag), o.pkg.Pin, o.source})
		}
		if !ui.Gate([]string{"name", "version", "update", "pin", "source"}, gateRows, updateColors, fmt.Sprintf("update %d package(s)", len(outdated))) {
			return nil
		}
	}

	// Phase 2: if every stored asset maps to a unique, distinct asset in the new release the choices carry over; otherwise
	// the prior selection can't be trusted and the whole candidate list is prompted afresh.
	var ready []syncJob
	for _, o := range outdated {
		ui.StepEnd()
		rel, err := provider.ReleaseAt(ctx, client, o.source, o.latestTag, ci.registry.SpecFor(pkgBaseName(o.key), o.source))
		if err != nil {
			ui.Fail("%s: %v", o.key, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: o.key, Reason: err.Error()})
			continue
		}
		// The version in asset filenames is the tag the assets hang off, not the one being installed after a pointer hop.
		chosens, clean := resolvePriorAssets(rel.Assets, o.pkg.Assets, assetVersion(rel))
		if !clean {
			pkgName, _, _ := config.ParseVersionSuffix(o.key)
			ac, acErr := asset.SelectAssetAuto(rel.Assets, cfg, "", pkgName)
			if acErr != nil {
				ui.Fail("%s: %v", o.key, acErr)
				hadErrors = true
				failedItems = append(failedItems, ui.Failure{Name: o.key, Reason: acErr.Error()})
				continue
			}
			picked, chErr := asset.PromptAssetsMulti(ac, o.key)
			if errors.Is(chErr, asset.ErrSkip) {
				continue
			}
			if chErr != nil {
				ui.Fail("%s: %v", o.key, chErr)
				hadErrors = true
				failedItems = append(failedItems, ui.Failure{Name: o.key, Reason: chErr.Error()})
				continue
			}
			chosens = picked
		}
		if len(chosens) == 0 {
			continue
		}
		chosens, err = withChecksums(ctx, client, o.source, rel, chosens)
		if err != nil {
			ui.Fail("%s: %v", o.key, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: o.key, Reason: err.Error()})
			continue
		}
		ready = append(ready, syncJob{key: o.key, source: o.source, pkg: o.pkg, release: rel, chosens: chosens})
	}

	if len(ready) == 0 {
		if hadErrors {
			ui.Failures("package", failedItems, args, pkgOf)
			return errSilent
		}
		return nil
	}

	var downloads []assetDownload
	cacheDirs := make([]string, len(ready))
	for i, r := range ready {
		cacheDir, err := dirs.ReleaseDir(r.source, r.release.TagName)
		if err != nil {
			ui.Fail("%s: %v", r.key, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.key, Reason: err.Error()})
			continue
		}
		cacheDirs[i] = cacheDir
		for _, a := range r.chosens {
			downloads = append(downloads, assetDownload{
				pkgIdx: i, source: r.source, tagName: r.release.DownloadTag(),
				cacheDir: cacheDir, displayName: r.key, asset: a,
			})
		}
	}
	ui.StepEnd()
	downloadErrs := downloadAllAssets(ctx, client, downloads, cfg.NumParallel)

	syncTasks := make([]parallel.Task[syncTaskResult], 0, len(ready))
	for i, r := range ready {
		if cacheDirs[i] == "" {
			continue
		}
		if err, failed := downloadErrs[i]; failed {
			ui.Fail("%s: %v", r.key, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.key, Reason: err.Error()})
			continue
		}
		syncTasks = append(syncTasks, parallel.Task[syncTaskResult]{
			Name: r.key,
			Run: func() (syncTaskResult, error) {
				ex, err := extractOverlay(dirs, r.key, config.NormalizeVersion(r.release.TagName), cacheDirs[i], r.key, r.chosens)
				if err != nil {
					return syncTaskResult{}, err
				}
				return syncTaskResult{r: r, extractResult: ex}, nil
			},
		})
	}

	updated := 0
	for _, res := range parallel.Run(cmd.Context(), syncTasks, cfg.NumParallel) {
		ui.StepEnd()
		if res.Err != nil {
			ui.Fail("%s: %v", res.Name, res.Err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: res.Name, Reason: res.Err.Error()})
			continue
		}
		tr := res.Value
		newVer := config.NormalizeVersion(tr.r.release.TagName)

		// Journalled against the version it comes from, so a failure below can restore ~/.gitbin and leave the manifest entry,
		// the only commit point, for the next run to retry.
		jrn := &journal{}
		keyDir := filepath.Dir(tr.pkgDir)
		oldPkgDir := oldRoot(keyDir)
		placed, err := installVersion(jrn, tr.extractResult, newVer)
		if err != nil {
			_ = os.RemoveAll(tr.stageDir)
			rollbackPkg(jrn, res.Name)
			ui.Fail("%s: %v", res.Name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: res.Name, Reason: err.Error()})
			continue
		}

		if len(tr.bins) == 0 && len(tr.fonts) == 0 {
			reason := fmt.Sprintf("no binaries or fonts found in %s", strings.Join(assetNames(tr.r.chosens), ", "))
			ui.Fail("%s: %s", res.Name, reason)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: res.Name, Reason: reason})
			rollbackPkg(jrn, res.Name)
			continue
		}

		pkgFailed := false
		var failReason string
		var newBin, newFont map[string]string
		var newBinDeclined, newFontDeclined []string

		// Carry the prior selection only when the full discovered bin set (selected + declined) is unchanged but for case;
		// otherwise reprompt from scratch, rename prompt included.
		if len(tr.bins) > 0 {
			pkgBase, _, pinned := config.ParseVersionSuffix(tr.r.key)
			found := binKeys(tr.bins)
			oldBin, oldDeclined := expandBinKeys(tr.r.pkg, found, assetVersion(tr.r.release))
			prev := append(sortedValues(oldBin), oldDeclined...)
			recase, foldOK := sameKeySetFold(found, prev)
			if len(prev) > 0 && foldOK {
				newBin = make(map[string]string, len(oldBin))
				for shimName, oldKey := range oldBin {
					newBin[shimName] = recase[oldKey]
				}
				newBinDeclined = make([]string, len(oldDeclined))
				for i, oldKey := range oldDeclined {
					newBinDeclined[i] = recase[oldKey]
				}
			} else {
				reserved := reservedShimNames(manifest, pkgBase)
				bin, declined, skip, selErr := selectAndNameBins(tr.bins, tr.r.key, res.Name, pinned, reserved)
				switch {
				case selErr != nil:
					ui.Fail("%s: %v", res.Name, selErr)
					hadErrors = true
					pkgFailed = true
					failReason = selErr.Error()
				case skip:
					pkgFailed = true
				default:
					newBin = bin
					newBinDeclined = declined
				}
			}
		}
		// A release can drop every bin, and the old shims still need removing.
		if !pkgFailed && (len(tr.r.pkg.Bin) > 0 || len(newBin) > 0) {
			installedBin, binErrs := syncBinShims(jrn, tr.pkgDir, tr.r.pkg.Bin, newBin, force)
			newBin = installedBin
			for _, e := range binErrs {
				ui.Fail("%s: %s: could not update shim: %v", res.Name, e.name, e.err)
				hadErrors = true
				pkgFailed = true
				if failReason == "" {
					failReason = fmt.Sprintf("%s: could not update shim: %v", e.name, e.err)
				}
			}
		}

		if !pkgFailed && len(tr.fonts) > 0 {
			pkgBase, _, _ := config.ParseVersionSuffix(tr.r.key)
			prev := tr.r.pkg.DiscoveredFonts()
			recase, foldOK := sameKeySetFold(fontKeys(tr.fonts), prev)
			if len(prev) > 0 && foldOK {
				newFont = make(map[string]string, len(tr.r.pkg.Font))
				for fontName, oldPath := range tr.r.pkg.Font {
					newFont[fontName] = recase[oldPath]
				}
				newFontDeclined = make([]string, len(tr.r.pkg.FontDeclined))
				for i, oldPath := range tr.r.pkg.FontDeclined {
					newFontDeclined[i] = recase[oldPath]
				}
			} else {
				fontReserved := reservedFontNames(manifest, pkgBase)
				font, declined, skip, selErr := selectAndNameFonts(tr.fonts, res.Name, fontReserved)
				switch {
				case selErr != nil:
					ui.Fail("%s: %v", res.Name, selErr)
					hadErrors = true
					pkgFailed = true
					if failReason == "" {
						failReason = selErr.Error()
					}
				case skip:
					pkgFailed = true
				default:
					newFont = font
					newFontDeclined = declined
				}
			}
		}
		// A release can drop every font, and the old ones still need uninstalling.
		if !pkgFailed && (len(tr.r.pkg.Font) > 0 || len(newFont) > 0) {
			installedFont, fontErrs, err := syncPkgFonts(jrn, placed, oldPkgDir, tr.r.pkg.Font, newFont)
			newFont = installedFont
			if err != nil {
				ui.Fail("%s: font dir: %v", res.Name, err)
				hadErrors = true
				pkgFailed = true
				if failReason == "" {
					failReason = fmt.Sprintf("font dir: %v", err)
				}
			}
			for _, e := range fontErrs {
				ui.Fail("%s: %s: could not install font: %v", res.Name, e.name, e.err)
				hadErrors = true
				pkgFailed = true
				if failReason == "" {
					failReason = fmt.Sprintf("%s: could not install font: %v", e.name, e.err)
				}
			}
		}

		if pkgFailed {
			if failReason != "" {
				failedItems = append(failedItems, ui.Failure{Name: res.Name, Reason: failReason})
			}
			rollbackPkg(jrn, res.Name)
			continue
		}
		for _, shimName := range sortedKeys(newBin) {
			ui.Out("%s: bin found [%s]", res.Name, shimName)
		}
		for _, fontName := range sortedKeys(newFont) {
			ui.Out("%s: font found [%s]", res.Name, fontName)
		}
		updated++

		manifest.Extracts[tr.r.key] = config.PackageEntry{
			Pin:          tr.r.pkg.Pin,
			Version:      newVer,
			Tag:          tr.r.release.TagName,
			Assets:       asset.TemplatizeAll(assetNames(tr.r.chosens), assetVersion(tr.r.release), pkgBaseName(tr.r.key)),
			Bin:          templatizeBins(newBin, assetVersion(tr.r.release), pkgBaseName(tr.r.key)),
			Font:         newFont,
			BinDeclined:  asset.TemplatizeAll(newBinDeclined, assetVersion(tr.r.release), pkgBaseName(tr.r.key)),
			FontDeclined: newFontDeclined,
		}

		// Only now: every undo above restores from the version the version file left.
		prune(res.Name, keyDir)
	}

	if updated > 0 {
		if renew {
			ui.Pass("renewed %d package(s)", updated)
		} else {
			ui.Pass("updated %d package(s)", updated)
		}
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

type shimSyncErr struct {
	name string
	err  error
}

// syncBinShims returns only the shims confirmed created. Every shim is journalled first. force lets a shim replace a
// file gitbin did not stamp.
func syncBinShims(jrn *journal, pkgDir string, oldBin, newBin map[string]string, force bool) (installedBin map[string]string, errs []shimSyncErr) {
	for shimName := range oldBin {
		if _, keep := newBin[shimName]; keep {
			continue
		}
		undo := shimUndo(shimName)
		if err := shim.Remove(shimName); err != nil {
			ui.Warn("%s: could not remove stale shim: %v", shimName, err)
			continue
		}
		jrn.Did("stale shim "+shimName, undo)
	}
	installedBin = make(map[string]string, len(newBin))
	for shimName, binKey := range newBin {
		binDir, binName := parseBinPath(binKey)
		// Journalled before the create: on Windows Create removes the existing shim first, so a failed create can destroy it.
		jrn.Did("shim "+shimName, shimUndo(shimName))
		if err := shim.Create(shimName, binName, pkgDir, binDir, force); err != nil {
			errs = append(errs, shimSyncErr{shimName, err})
			continue
		}
		installedBin[shimName] = binKey
	}
	return installedBin, errs
}

// The manifest entry is never touched, so the next run retries from the restored state.
func rollbackPkg(jrn *journal, name string) {
	for _, err := range jrn.Rollback() {
		ui.Warn("%s: could not roll back: %v", name, err)
	}
}

type fontSyncErr struct {
	name string
	err  error
}

// syncPkgFonts returns only the fonts confirmed installed, journalling each against oldPkgDir.
func syncPkgFonts(jrn *journal, pkgDir, oldPkgDir string, oldFont, newFont map[string]string) (installedFont map[string]string, errs []fontSyncErr, err error) {
	if len(oldFont) == 0 && len(newFont) == 0 {
		return nil, nil, nil
	}
	fontsDir, err := ensureFontDir()
	if err != nil {
		return nil, nil, err
	}
	installedFont = make(map[string]string, len(newFont))
	for fontName, fontPath := range newFont {
		srcPath := filepath.Join(pkgDir, filepath.FromSlash(fontPath))
		// Journalled before the install: installFont clears the destination first.
		jrn.Did("font "+fontName, fontUndo(fontPath, oldFont[fontName], oldPkgDir, fontsDir))
		if installErr := installFont(srcPath, fontsDir); installErr != nil {
			errs = append(errs, fontSyncErr{fontName, installErr})
			continue
		}
		installedFont[fontName] = fontPath
	}
	for _, fontPath := range staleFontPaths(oldFont, sortedValues(newFont)) {
		if err := uninstallFont(fontPath, fontsDir); err != nil {
			ui.Warn("%s: could not remove stale font: %v", filepath.Base(fontPath), err)
			continue
		}
		jrn.Did("stale font "+filepath.Base(fontPath), fontUndo("", fontPath, oldPkgDir, fontsDir))
	}
	return installedFont, errs, nil
}

// resolvePriorAssets maps previously selected assets onto the new release. A stored name is a template (asset.Templatize);
// one without placeholders is found by hint, allowing only a bump to newVersion. Unless every stored asset resolves to a
// single, distinct asset it returns false, and the package is prompted afresh.
func resolvePriorAssets(assets []provider.Asset, oldNames []string, newVersion string) ([]provider.Asset, bool) {
	if len(oldNames) == 0 {
		return nil, false
	}
	chosens := make([]provider.Asset, 0, len(oldNames))
	seen := make(map[string]bool, len(oldNames))
	for _, name := range oldNames {
		match, ok := resolvePriorAsset(assets, name, newVersion)
		if !ok || seen[match.Name] {
			return nil, false
		}
		seen[match.Name] = true
		chosens = append(chosens, match)
	}
	return chosens, true
}
