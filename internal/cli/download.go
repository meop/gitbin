package cli

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/asset"
	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
)

func newDownloadCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "download <name> [name...]",
		Aliases: []string{"d", "dl", "down"},
		Short:   "Download release assets without extracting",
		Args:    cobra.MinimumNArgs(1),
		RunE:    runDownload,
	}
	cmd.Flags().String("path", "", "Destination directory (default: ~/.gitbin/download/)")
	addSkipHashCheckFlag(cmd)
	return cmd
}

func runDownload(cmd *cobra.Command, args []string) error {
	destPath, _ := cmd.Flags().GetString("path")
	ctx := cmd.Context()
	ci, err := initCommand(ctx, cmdOptions{Lock: true, Manifest: true, GH: true, Registry: true, SkipHashCheck: true})
	if err != nil {
		return err
	}
	defer ci.close()
	cfg := ci.cfg
	client := ci.client
	dirs := ci.dirs

	type dlJob struct {
		name    string
		source  string
		version string
		pinned  bool
		release provider.Release
		chosen  provider.Asset
	}

	// Picking may prompt, so it waits for a sequential phase: prompts must never run inside parallel workers.
	type resolved struct {
		job dlJob
		ac  asset.AssetCandidates
	}

	tasks := make([]parallel.Task[resolved], 0, len(args))
	var hadErrors bool
	var failedItems []ui.Failure
	for _, arg := range args {
		name, ver, pinned := config.ParseVersionSuffix(arg)
		pick, err := chooseSource(ctx, ci, name, ver)
		if err != nil {
			ui.Fail("%s: %v", name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: name, Reason: err.Error()})
			continue
		}
		name, source := pick.name, pick.source
		tasks = append(tasks, parallel.Task[resolved]{
			Name: name,
			Run: func() (resolved, error) {
				rel, err := releaseOf(ctx, client, pick, ver)
				if err != nil {
					return resolved{}, err
				}
				ac, err := asset.SelectAssetAuto(rel.Assets, cfg, "", name)
				if err != nil {
					return resolved{}, err
				}
				return resolved{
					job: dlJob{name: name, source: source, version: ver, pinned: pinned, release: rel},
					ac:  ac,
				}, nil
			},
		})
	}

	var pending []resolved
	for _, res := range parallel.Run(cmd.Context(), tasks, cfg.NumParallel) {
		if res.Err != nil {
			ui.Fail("%s: %v", res.Name, res.Err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: res.Name, Reason: res.Err.Error()})
			continue
		}
		pending = append(pending, res.Value)
	}
	if len(pending) == 0 {
		if hadErrors {
			ui.Failures("asset", failedItems, args, pkgOf)
			return errSilent
		}
		return nil
	}

	// The gate comes before any asset prompt or download, so it has no asset column.
	introRows := make([][]string, 0, len(pending))
	for _, p := range pending {
		introRows = append(introRows, []string{p.job.name, config.NormalizeVersion(p.job.release.TagName), p.job.source})
	}
	if !ui.Gate([]string{"name", "version", "source"}, introRows, []func(string) string{nil, colorfn(cfg, "new"), nil}, fmt.Sprintf("download %d asset(s)", len(pending))) {
		return nil
	}

	var ready []dlJob
	for _, p := range pending {
		ui.StepEnd()
		chosen, err := asset.PromptFromCandidates(p.ac, p.job.name)
		if errors.Is(err, asset.ErrSkip) {
			continue
		}
		if err != nil {
			ui.Fail("%s: %v", p.job.name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: p.job.name, Reason: err.Error()})
			continue
		}
		job := p.job
		checked, err := withChecksums(ctx, client, job.source, job.release, []provider.Asset{chosen})
		if err != nil {
			ui.Fail("%s: %v", p.job.name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: p.job.name, Reason: err.Error()})
			continue
		}
		job.chosen = checked[0]
		ready = append(ready, job)
	}
	if len(ready) == 0 {
		if hadErrors {
			ui.Failures("asset", failedItems, args, pkgOf)
			return errSilent
		}
		return nil
	}

	// The shared pool skips an asset already cached: release assets are immutable once published.
	var downloads []assetDownload
	dests := make([]string, len(ready))
	for i, r := range ready {
		dest := destPath
		if dest == "" {
			var err error
			dest, err = dirs.ReleaseDir(r.source, r.release.TagName)
			if err != nil {
				ui.Fail("%s: %v", r.name, err)
				hadErrors = true
				failedItems = append(failedItems, ui.Failure{Name: r.name, Reason: err.Error()})
				continue
			}
		}
		dests[i] = dest
		downloads = append(downloads, assetDownload{
			pkgIdx: i, source: r.source, tagName: r.release.DownloadTag(),
			cacheDir: dest, displayName: r.name, asset: r.chosen,
		})
	}
	ui.StepEnd()
	downloadErrs := downloadAllAssets(ctx, client, downloads, cfg.NumParallel)

	successCount := 0
	for i, r := range ready {
		if dests[i] == "" {
			continue
		}
		if err, failed := downloadErrs[i]; failed {
			ui.Fail("%s: %v", r.name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.name, Reason: err.Error()})
			continue
		}
		if err := verifyAssetDigest(r.chosen.Digest, filepath.Join(dests[i], r.chosen.Name)); err != nil {
			ui.Fail("%s: %v", r.name, err)
			hadErrors = true
			failedItems = append(failedItems, ui.Failure{Name: r.name, Reason: err.Error()})
			continue
		}
		successCount++
	}
	if successCount > 0 {
		ui.Pass("downloaded %d asset(s)", successCount)
	}
	ui.Failures("asset", failedItems, args, pkgOf)

	if hadErrors {
		return errSilent
	}
	return nil
}
