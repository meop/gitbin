package cli

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/shim"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/golie/tidy"
	"github.com/meop/golie/ui"
)

func newTidyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "tidy",
		Aliases: []string{"t", "ti", "cl", "clean"},
		Short:   "Clean unused downloads and orphaned items",
		Args:    cobra.NoArgs,
		RunE:    runTidy,
	}
	cmd.Flags().Bool("all", false, "Remove all cached assets regardless of installation status")
	return cmd
}

func runTidy(cmd *cobra.Command, args []string) error {
	ci, err := initCommand(context.Background(), cmdOptions{Lock: true, Manifest: true, Registry: true})
	if err != nil {
		return err
	}
	defer ci.close()
	cfg := ci.cfg
	manifest := ci.manifest

	all, _ := cmd.Flags().GetBool("all")
	releaseDir, err := store.ReleaseBaseDir()
	if err != nil {
		ui.Fail("%v", err)
		return errSilent
	}

	if all {
		if dryRun {
			ui.Out("remove all cached assets in %s", releaseDir)
		} else {
			if !ui.Confirm("remove all download(s)") {
				return nil
			}
			if err := os.RemoveAll(releaseDir); err != nil {
				ui.Fail("%v", err)
				return errSilent
			}
			ui.Pass("removed all cached assets")
			_ = os.MkdirAll(releaseDir, 0755)
		}
		return nil
	}

	tidied := []bool{
		cleanBrokenInstalls(manifest, releaseDir),
		cleanOrphanedBinShims(manifest),
		cleanOrphanedFonts(manifest, releaseDir),
		cleanOrphanedExtracts(manifest),
		cleanOrphanedReleases(releaseDir, manifest),
		cleanOrphanedHosts(manifest, ci.registry),
		cleanStaleHTTPCache(cfg),
	}
	if !slices.Contains(tidied, true) {
		ui.Out("nothing to tidy")
	}
	return nil
}

func pruneExtract(path, pkgsDir string) error { return tidy.PruneExtract(path, pkgsDir) }

func pruneDownloadVersion(releaseDir, src, version string) {
	tidy.PruneDownloadVersion(releaseDir, src, version)
}

func tidyDirs() (tidy.Dirs, error) {
	l, err := store.Layout()
	if err != nil {
		return tidy.Dirs{}, err
	}
	return tidy.DirsOf(l)
}

// cleanBrokenInstalls removes entries whose shim or extract is missing, and trims those with only some shims missing.
func cleanBrokenInstalls(manifest *config.Manifest, releaseDir string) bool {
	dirs, err := tidyDirs()
	if err != nil {
		return false
	}
	dirs.Downloads = releaseDir

	items := tidy.FindBroken(manifest, dirs)
	if len(items) == 0 {
		return false
	}

	rows := make([][]string, len(items))
	for i, it := range items {
		rows[i] = []string{it.Key, it.Issue}
	}
	if !ui.Gate([]string{"name", "issue"}, rows, nil, fmt.Sprintf("remove %d broken install(s)", len(items))) {
		return true
	}

	manifestTouched := false
	for _, it := range items {
		// A shim that will not delete keeps its entry: dropping it would make a file gitbin owns an orphan only the next tidy
		// could name, and the font sweep never would.
		changed, stuck := tidy.RemoveBroken(manifest, it, dirs)
		for _, st := range stuck {
			ui.Fail("%s: could not remove shim: %v", filepath.Base(st.Path), st.Err)
		}
		manifestTouched = manifestTouched || changed
	}

	if manifestTouched {
		if err := saveManifest(manifest); err != nil {
			return true
		}
	}
	ui.Pass("removed %d broken install(s)", len(items))
	return true
}

// The font is tracked, so gitbin owns it and may clean up a partial remnant (file or registry entry).
func cleanOrphanedFonts(manifest *config.Manifest, releaseDir string) bool {
	fontsDir, err := userFontDir()
	if err != nil {
		return false
	}
	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		return false
	}

	type fontItem struct {
		tableRow    []string
		manifestKey string
		fontName    string
		fontFile    string
	}
	var items []fontItem

	for key, pkg := range manifest.Extracts {
		for fontName, fontPath := range pkg.Font {
			if !fontInstalled(fontPath, fontsDir) {
				items = append(items, fontItem{
					tableRow:    []string{key, fontName},
					manifestKey: key,
					fontName:    fontName,
					fontFile:    filepath.Base(fontPath),
				})
			}
		}
	}

	if len(items) == 0 {
		return false
	}

	slices.SortFunc(items, func(a, b fontItem) int {
		if c := strings.Compare(a.tableRow[0], b.tableRow[0]); c != 0 {
			return c
		}
		return strings.Compare(a.tableRow[1], b.tableRow[1])
	})
	fontRows := make([][]string, len(items))
	for i, it := range items {
		fontRows[i] = it.tableRow
	}
	if !ui.Gate([]string{"package", "font"}, fontRows, nil, fmt.Sprintf("remove %d orphaned font(s)", len(items))) {
		return true
	}

	manifestTouched := false
	for _, it := range items {
		if err := os.Remove(filepath.Join(fontsDir, it.fontFile)); err != nil && !os.IsNotExist(err) {
			ui.Fail("%s: could not remove font: %v", it.fontFile, err)
			continue
		}
		unregisterFont(it.fontFile)

		entry, ok := manifest.Extracts[it.manifestKey]
		if !ok {
			continue
		}
		delete(entry.Font, it.fontName)
		manifest.Extracts[it.manifestKey] = entry
		if len(entry.AllBins()) == 0 && len(entry.AllFonts()) == 0 {
			baseName, _, _ := config.ParseVersionSuffix(it.manifestKey)
			if src, ok := manifest.Sources[baseName]; ok {
				pruneDownloadVersion(releaseDir, src, entry.Version)
			}
			manifest.RemoveExtract(it.manifestKey)
			_ = pruneExtract(filepath.Join(pkgsDir, it.manifestKey), pkgsDir)
		}
		manifestTouched = true
	}

	if manifestTouched {
		if err := saveManifest(manifest); err != nil {
			return true
		}
	}
	ui.Pass("removed %d orphaned font(s)", len(items))
	return true
}

func cleanOrphanedBinShims(manifest *config.Manifest) bool {
	binDir, err := store.BinDir()
	if err != nil {
		return false
	}

	paths := tidy.FindOrphanShims(manifest, binDir, []string{exeName(binGitbin)}, shim.IsShim)
	binRows := make([][]string, len(paths))
	for i, p := range paths {
		binRows[i] = []string{filepath.Base(p)}
	}

	if len(paths) == 0 {
		return false
	}

	if !ui.Gate([]string{"name"}, binRows, nil, fmt.Sprintf("remove %d orphaned bin(s)", len(paths))) {
		return true
	}

	removed := 0
	for _, p := range paths {
		if err := os.Remove(p); err != nil {
			ui.Fail("%s: %v", p, err)
			continue
		}
		removed++
	}
	if removed > 0 {
		ui.Pass("removed %d orphaned bin(s)", removed)
	}
	return true
}

func orphanState(o tidy.OrphanExtract) string {
	if o.Leftover {
		return "left over"
	}
	return "not installed"
}

func cleanOrphanedExtracts(manifest *config.Manifest) bool {
	pkgsDir, err := store.ExtractsDir()
	if err != nil {
		return false
	}

	var paths []string
	var extRows [][]string
	for _, o := range tidy.FindOrphanExtracts(manifest, pkgsDir) {
		paths = append(paths, o.Path)
		extRows = append(extRows, []string{o.Key, orphanState(o)})
	}

	if len(paths) == 0 {
		return false
	}

	if !ui.Gate([]string{"name", "state"}, extRows, nil, fmt.Sprintf("remove %d orphaned extract(s)", len(paths))) {
		return true
	}

	removed := 0
	for _, p := range paths {
		if err := pruneExtract(p, pkgsDir); err != nil {
			ui.Fail("%s: %v", p, err)
			continue
		}
		removed++
	}
	if removed > 0 {
		ui.Pass("removed %d orphaned extract(s)", removed)
	}
	return true
}

// download/<host>/<owner>/<repo>
const sourceDepth = 3

func cleanOrphanedReleases(releaseDir string, manifest *config.Manifest) bool {
	var toRemove []string
	var dlRows [][]string
	for _, o := range tidy.FindOrphanDownloads(manifest, releaseDir, sourceDepth) {
		toRemove = append(toRemove, o.Path)
		dlRows = append(dlRows, []string{o.Package(), o.Version, o.File})
	}

	if len(toRemove) == 0 {
		return false
	}

	if !ui.Gate([]string{"package", "version", "file"}, dlRows, nil, fmt.Sprintf("remove %d orphaned download(s)", len(toRemove))) {
		return true
	}

	removed := 0
	for _, p := range toRemove {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			ui.Fail("%s: %v", p, err)
			continue
		}
		removed++
	}
	tidy.PruneEmptyDirs(releaseDir)
	if removed > 0 {
		ui.Pass("removed %d orphaned download(s)", removed)
	}
	return true
}

// A host's provider is kept only while an install needs it and nothing else says it.
func cleanOrphanedHosts(manifest *config.Manifest, reg config.Registry) bool {
	hosts := tidy.FindOrphanHosts(manifest)
	for host := range manifest.Hosts {
		if _, stated := reg.Hosts[host]; stated && !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	if len(hosts) == 0 {
		return false
	}
	slices.Sort(hosts)
	rows := make([][]string, len(hosts))
	for i, h := range hosts {
		rows[i] = []string{h, manifest.Hosts[h].Provider}
	}
	if !ui.Gate([]string{"host", "provider"}, rows, nil, fmt.Sprintf("remove %d unused host(s)", len(hosts))) {
		return true
	}
	for _, h := range hosts {
		delete(manifest.Hosts, h)
	}
	if err := saveManifest(manifest); err != nil {
		return true
	}
	ui.Pass("removed %d unused host(s)", len(hosts))
	return true
}

func cleanStaleHTTPCache(cfg *config.Settings) bool {
	cacheDir, err := store.HTTPCacheDir()
	if err != nil {
		return false
	}
	ttl, err := time.ParseDuration(cfg.CacheTTL)
	if err != nil || ttl <= 0 {
		return false
	}
	stale := time.Now().Add(-ttl)

	var paths []string
	_ = filepath.WalkDir(cacheDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.ModTime().Before(stale) {
			paths = append(paths, p)
		}
		return nil
	})

	if len(paths) == 0 {
		return false
	}

	if !ui.Gate([]string{"cached api answer"}, [][]string{{fmt.Sprintf("%d older than %s", len(paths), cfg.CacheTTL)}}, nil, fmt.Sprintf("remove %d stale api answer(s)", len(paths))) {
		return true
	}

	removed := 0
	for _, p := range paths {
		if err := os.Remove(p); err != nil {
			ui.Fail("%s: %v", p, err)
			continue
		}
		removed++
	}
	tidy.PruneEmptyDirs(cacheDir)
	if removed > 0 {
		ui.Pass("removed %d stale api answer(s)", removed)
	}
	return true
}
