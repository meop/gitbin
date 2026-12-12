package cli

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/gitbin/internal/asset"
	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/shim"
	"github.com/meop/golie/manifest"
	"github.com/meop/golie/ui"
)

func newAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "add <name> [name...]",
		Aliases: []string{"a", "ad", "in", "install"},
		Short:   "Add packages from releases",
		Args:    cobra.MinimumNArgs(1),
		RunE:    runAdd,
	}
	addForceFlag(cmd)
	addSkipHashCheckFlag(cmd)
	return cmd
}

type installJob struct {
	name    string
	source  string
	version string
	pinned  bool
}

func (j installJob) pin() string {
	if !j.pinned {
		return manifest.PinLatest
	}
	return manifest.Pin(j.version)
}

func (j installJob) key() string {
	if !j.pinned {
		return j.name
	}
	return manifest.Key(j.name, j.version)
}

type shimPlan struct {
	key          string
	jobName      string
	source       string
	pkgDir       string
	stageDir     string
	versionDir   string
	placedDir    string
	assets       []string
	bin          map[string]string
	font         map[string]string
	binDeclined  []string
	fontDeclined []string
	pin          string
	version      string
	tag          string
	// assetVersion is the version the assets and their contents are named by
	assetVersion string
}

type jobWithRelease struct {
	job     installJob
	release provider.Release
	chosens []provider.Asset
}

type installTaskResult struct {
	r jobWithRelease
	extractResult
}

func runAdd(cmd *cobra.Command, args []string) error {
	force, _ := cmd.Flags().GetBool("force")
	ctx := cmd.Context()
	ci, err := initCommand(ctx, cmdOptions{Lock: true, Manifest: true, GH: true, Shim: true, Dirs: true, Registry: true, SkipHashCheck: true})
	if err != nil {
		return err
	}
	defer ci.close()
	cfg := ci.cfg
	manifest := ci.manifest
	client := ci.client
	dirs := ci.dirs

	var resolved []jobWithRelease
	var hadErrors bool
	var failedItems []ui.Failure

	for _, arg := range args {
		ui.StepEnd()
		pkgName, ver, pinned := config.ParseVersionSuffix(arg)

		if pkgName == binGitbin {
			hadErrors = true
			failedItems = append(failedItems, refuseItself("add", len(args) == 1)...)
			continue
		}
		pick, err := chooseSource(ctx, ci, pkgName, ver)
		if err != nil {
			ui.Fail("%s: %v", pkgName, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: pkgName, Reason: err.Error()})
			continue
		}
		// an alias is another way to say a name, never another name to install under
		pkgName = pick.name
		source := pick.source
		if pkgName == binGitbin {
			hadErrors = true
			failedItems = append(failedItems, refuseItself("add", len(args) == 1)...)
			continue
		}

		partialJob := installJob{name: pkgName, version: ver, pinned: pinned}
		if entry, exists := manifest.Extracts[partialJob.key()]; exists {
			ui.Out("%s: already added → %s, [gitbin renew] puts a fresh copy back", pkgName, entry.Version)
			continue
		}
		if !pinned {
			if existing, found := manifest.FindBySource(source); found && existing != pkgName {
				ui.Out("%s: already added as %s", pkgName, existing)
				continue
			}
		}

		rel, err := releaseOf(ctx, client, pick, ver)
		if err != nil {
			ui.Fail("%s: %v", pkgName, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: pkgName, Reason: err.Error()})
			continue
		}

		resolved = append(resolved, jobWithRelease{
			job:     installJob{name: pkgName, source: source, version: ver, pinned: pinned},
			release: rel,
		})
	}

	if len(resolved) == 0 {
		if hadErrors {
			ui.Failures("package", failedItems, args, pkgOf)
			return errSilent
		}
		return nil
	}

	// The gate comes before any asset prompt or download, so it has no asset column.
	introRows := make([][]string, 0, len(resolved))
	for _, r := range resolved {
		introRows = append(introRows, []string{r.job.key(), config.NormalizeVersion(r.release.TagName), r.job.pin(), r.job.source})
	}
	if !ui.Gate([]string{"name", "version", "pin", "source"}, introRows, []func(string) string{nil, colorfn(cfg, "new"), nil, nil}, fmt.Sprintf("add %d package(s)", len(resolved))) {
		return nil
	}

	var ready []jobWithRelease
	for _, r := range resolved {
		ac, err := asset.SelectAssetAuto(r.release.Assets, cfg, "", r.job.name)
		if err != nil {
			ui.Fail("%s: %v", r.job.name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.job.name, Reason: err.Error()})
			continue
		}
		// A first add confirms even an unambiguous asset: a wrong auto-pick is most consequential and least noticed then.
		if ac.Chosen.Name != "" && !asset.Unattended() {
			ac.Compatible = []provider.Asset{ac.Chosen}
			ac.Chosen = provider.Asset{}
		}
		chosens, err := asset.PromptAssetsMulti(ac, r.job.name)
		if errors.Is(err, asset.ErrSkip) {
			continue
		}
		if err != nil {
			ui.Fail("%s: %v", r.job.name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.job.name, Reason: err.Error()})
			continue
		}
		chosens, err = withChecksums(ctx, client, r.job.source, r.release, chosens)
		if err != nil {
			ui.Fail("%s: %v", r.job.name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.job.name, Reason: err.Error()})
			continue
		}
		r.chosens = chosens
		ready = append(ready, r)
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
		cacheDir, err := dirs.ReleaseDir(r.job.source, r.release.TagName)
		if err != nil {
			ui.Fail("%s: %v", r.job.name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.job.name, Reason: err.Error()})
			continue
		}
		cacheDirs[i] = cacheDir
		for _, a := range r.chosens {
			downloads = append(downloads, assetDownload{
				pkgIdx: i, source: r.job.source, tagName: r.release.DownloadTag(),
				cacheDir: cacheDir, displayName: r.job.name, asset: a,
			})
		}
	}
	ui.StepEnd()
	downloadErrs := downloadAllAssets(ctx, client, downloads, cfg.NumParallel)

	installTasks := make([]parallel.Task[installTaskResult], 0, len(ready))
	for i, r := range ready {
		if cacheDirs[i] == "" {
			continue
		}
		if err, failed := downloadErrs[i]; failed {
			ui.Fail("%s: %v", r.job.name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.job.name, Reason: err.Error()})
			continue
		}
		installTasks = append(installTasks, parallel.Task[installTaskResult]{
			Name: r.job.name,
			Run: func() (installTaskResult, error) {
				ex, err := extractOverlay(dirs, r.job.key(), config.NormalizeVersion(r.release.TagName), cacheDirs[i], r.job.name, r.chosens)
				if err != nil {
					return installTaskResult{}, err
				}
				return installTaskResult{r: r, extractResult: ex}, nil
			},
		})
	}

	installResults := parallel.Run(cmd.Context(), installTasks, cfg.NumParallel)
	// a stage that is not swapped in goes with the command
	for _, res := range installResults {
		if res.Err == nil {
			defer func() { _ = os.RemoveAll(res.Value.stageDir) }()
		}
	}

	var shimPlans []shimPlan

	for _, res := range installResults {
		ui.StepEnd()
		if res.Err != nil {
			ui.Fail("%s: %v", res.Name, res.Err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: res.Name, Reason: res.Err.Error()})
			continue
		}
		tr := res.Value
		r := tr.r

		if len(tr.bins) == 0 && len(tr.fonts) == 0 {
			reason := fmt.Sprintf("no binaries or fonts found in %s", strings.Join(assetNames(r.chosens), ", "))
			ui.Fail("%s: %s", r.job.name, reason)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.job.name, Reason: reason})
			continue
		}

		var bin map[string]string
		var binDeclined []string
		if len(tr.bins) > 0 {
			key := r.job.key()
			_, _, pinned := config.ParseVersionSuffix(key)

			reserved := reservedShimNames(manifest, r.job.name)
			for _, prev := range shimPlans {
				if prev.jobName == r.job.name {
					continue
				}
				for shimName := range prev.bin {
					reserved[shimName] = prev.jobName
				}
			}
			selectedBin, declined, skip, err := selectAndNameBins(tr.bins, key, r.job.name, pinned, reserved)
			if err != nil {
				ui.Fail("%s: %v", r.job.name, err)
				hadErrors = true
				failedItems = append(failedItems, ui.Failure{Name: r.job.name, Reason: err.Error()})
				continue
			}
			if skip {
				continue
			}
			bin = selectedBin
			binDeclined = declined
		}

		var font map[string]string
		var fontDeclined []string
		if len(tr.fonts) > 0 {
			fontReserved := reservedFontNames(manifest, r.job.name)
			for _, prev := range shimPlans {
				if prev.jobName == r.job.name {
					continue
				}
				for fontName := range prev.font {
					fontReserved[fontName] = prev.jobName
				}
			}
			selectedFont, declined, skip, err := selectAndNameFonts(tr.fonts, r.job.name, fontReserved)
			if err != nil {
				ui.Fail("%s: %v", r.job.name, err)
				hadErrors = true
				failedItems = append(failedItems, ui.Failure{Name: r.job.name, Reason: err.Error()})
				continue
			}
			if skip {
				continue
			}
			font = selectedFont
			fontDeclined = declined
		}

		if len(bin) == 0 && len(font) == 0 {
			continue
		}

		shimPlans = append(shimPlans, shimPlan{
			key:          r.job.key(),
			jobName:      r.job.name,
			source:       r.job.source,
			pkgDir:       tr.pkgDir,
			stageDir:     tr.stageDir,
			versionDir:   tr.versionDir,
			assets:       assetNames(r.chosens),
			bin:          bin,
			font:         font,
			binDeclined:  binDeclined,
			fontDeclined: fontDeclined,
			pin:          r.job.pin(),
			version:      config.NormalizeVersion(r.release.TagName),
			tag:          r.release.TagName,
			assetVersion: assetVersion(r.release),
		})
	}

	if len(shimPlans) == 0 {
		if hadErrors {
			ui.Failures("package", failedItems, args, pkgOf)
			return errSilent
		}
		return nil
	}

	type installRow struct{ pkg, version, artifact, target string }
	var tableRows []installRow
	totalFonts := 0
	for _, p := range shimPlans {
		for _, shimName := range slices.Sorted(maps.Keys(p.bin)) {
			tableRows = append(tableRows, installRow{p.key, p.version, p.bin[shimName], shimName})
		}
		for _, fontName := range slices.Sorted(maps.Keys(p.font)) {
			tableRows = append(tableRows, installRow{p.key, p.version, p.font[fontName], fontName})
			totalFonts++
		}
	}
	if len(tableRows) > 0 {
		rows := make([][]string, len(tableRows))
		for i, r := range tableRows {
			rows[i] = []string{r.pkg, r.version, r.artifact, r.target}
		}
		ui.Table([]string{"name", "version", "artifact", "target"}, rows, nil)
	}
	totalBins := len(tableRows) - totalFonts
	var confirmMsg string
	switch {
	case totalBins > 0 && totalFonts > 0:
		confirmMsg = fmt.Sprintf("create %d bin(s) and %d font(s)", totalBins, totalFonts)
	case totalBins > 0:
		confirmMsg = fmt.Sprintf("create %d bin(s)", totalBins)
	default:
		confirmMsg = fmt.Sprintf("install %d font(s)", totalFonts)
	}
	if !ui.Confirm(confirmMsg) {
		if hadErrors {
			return errSilent
		}
		return nil
	}

	successCount := 0
	for _, p := range shimPlans {
		existing := manifest.Extracts[p.key]

		// The manifest entry is the commit; a package that fails below is put back to what was installed before.
		jrn := &journal{}
		keyDir := filepath.Dir(p.pkgDir)
		oldPkgDir := oldRoot(keyDir)
		placed, err := installVersion(jrn, extractResult{pkgDir: p.pkgDir, stageDir: p.stageDir, versionDir: p.versionDir}, p.version)
		if err != nil {
			rollbackPkg(jrn, p.jobName)
			ui.Fail("%s: %v", p.jobName, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: p.jobName, Reason: err.Error()})
			continue
		}

		p.placedDir = placed
		installedBin, installedFont, failed, failReason := applyShimPlan(p, force, jrn, existing, oldPkgDir, shim.Create, ensureFontDir, installFont)
		if failed {
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: p.jobName, Reason: failReason})
			rollbackPkg(jrn, p.jobName)
			continue
		}
		manifest.Sources[p.jobName] = p.source
		ci.hosts.Remember(manifest, hostOf(p.source))
		manifest.Extracts[p.key] = config.PackageEntry{
			Pin:          p.pin,
			Version:      p.version,
			Tag:          p.tag,
			Assets:       asset.TemplatizeAll(p.assets, p.assetVersion, p.jobName),
			Bin:          templatizeBins(installedBin, p.assetVersion, p.jobName),
			Font:         installedFont,
			BinDeclined:  asset.TemplatizeAll(p.binDeclined, p.assetVersion, p.jobName),
			FontDeclined: p.fontDeclined,
		}
		prune(p.jobName, keyDir)
		successCount++
	}
	if successCount > 0 {
		ui.Pass("installed %d package(s)", successCount)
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

// applyShimPlan returns only what succeeded, so a failed shim or font is never recorded as installed.
func applyShimPlan(
	p shimPlan,
	force bool,
	jrn *journal,
	prev config.PackageEntry,
	oldPkgDir string,
	createShim func(shimName, binaryName, pkgDir, binSubdir string, force bool) error,
	ensureFontDirFn func() (string, error),
	installFontFn func(srcPath, fontsDir string) error,
) (installedBin, installedFont map[string]string, failed bool, failReason string) {
	installedBin = make(map[string]string, len(p.bin))
	for shimName, binsKey := range p.bin {
		binDir, binName := parseBinPath(binsKey)
		jrn.Did("shim "+shimName, shimUndo(shimName))
		if err := createShim(shimName, binName, p.pkgDir, binDir, force); err != nil {
			ui.Fail("%s: %s: could not create shim: %v", p.jobName, shimName, err)
			failed = true
			if failReason == "" {
				failReason = fmt.Sprintf("%s: could not create shim: %v", shimName, err)
			}
			continue
		}
		installedBin[shimName] = binsKey
	}

	installedFont = make(map[string]string, len(p.font))
	if len(p.font) > 0 {
		fontsDir, err := ensureFontDirFn()
		if err != nil {
			ui.Fail("%s: font dir: %v", p.jobName, err)
			failed = true
			if failReason == "" {
				failReason = fmt.Sprintf("font dir: %v", err)
			}
		} else {
			fontNames := make([]string, 0, len(p.font))
			for fontName := range p.font {
				fontNames = append(fontNames, fontName)
			}
			slices.Sort(fontNames)
			for _, fontName := range fontNames {
				srcPath := filepath.Join(p.placedDir, filepath.FromSlash(p.font[fontName]))
				jrn.Did("font "+fontName, fontUndo(p.font[fontName], prev.Font[fontName], oldPkgDir, fontsDir))
				if err := installFontFn(srcPath, fontsDir); err != nil {
					ui.Fail("%s: %s: could not install font: %v", p.jobName, fontName, err)
					failed = true
					if failReason == "" {
						failReason = fmt.Sprintf("%s: could not install font: %v", fontName, err)
					}
					continue
				}
				installedFont[fontName] = p.font[fontName]
			}
		}
	}
	return installedBin, installedFont, failed, failReason
}
