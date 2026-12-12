package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/gitbin/internal/asset"
	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/gh"
	"github.com/meop/gitbin/internal/gitlab"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/resolve"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/golie/ui"
)

var skipHashCheck bool

const msgAllUpToDate = "all packages are up to date"

const msgGitbinUpToDate = "gitbin is up to date"

// gitbin is never one of its own installed packages. Commands that leave the install alone (info, download, upgrade)
// do not refuse it.
const msgItself = "cannot %s itself"

var errSilent = errors.New("")

func isItself(arg string) bool { return pkgOf(arg) == binGitbin }

// ui.Failures ranks a failure by its package when typed without its pin.
func pkgOf(name string) string {
	pkg, _, _ := config.ParseVersionSuffix(name)
	return pkg
}

// refuseItself returns the failures owed to the closing table: none when gitbin was named alone, since the line just
// printed is the whole run.
func refuseItself(op string, alone bool) []ui.Failure {
	reason := fmt.Sprintf(msgItself, op)
	ui.Fail("%s: %s", binGitbin, reason)
	if alone {
		return nil
	}
	return []ui.Failure{{Name: binGitbin, Reason: reason}}
}

// upgrade is refused only for a gitbin its installer did not place; the path names who upgrades it.
const msgCannotUpgradeItself = "%s: cannot upgrade itself, running from %s"

const msgNoMatch = "no packages matched"

type cmdInit struct {
	cfg      *config.Settings
	manifest *config.Manifest
	registry config.Registry
	unlock   func()
	client   provider.Provider
	router   *provider.Router
	hosts    *provider.Hosts
	resolver *resolve.Resolver
	dirs     store.Dirs
}

type extractResult struct {
	pkgDir     string
	stageDir   string
	versionDir string
	bins       []asset.BinCandidate
	fonts      []asset.FontCandidate
}

type cmdOptions struct {
	Lock          bool
	Manifest      bool
	GH            bool
	Shim          bool
	Dirs          bool
	Registry      bool
	SkipHashCheck bool
}

func initCommand(ctx context.Context, opts cmdOptions) (*cmdInit, error) {
	ci := &cmdInit{dirs: store.NewLocalDirs()}

	if opts.Lock {
		unlock, err := config.AcquireLock()
		if err != nil {
			ui.Fail("%v", err)
			return nil, errSilent
		}
		ci.unlock = unlock
	}

	cfg, err := config.LoadSettings()
	if err != nil {
		ui.Fail("could not load settings: %v", err)
		return nil, ci.fail()
	}
	ci.cfg = cfg
	ui.SetColorResolver(func(role string) func(string) string { return colorfn(cfg, role) })
	if opts.SkipHashCheck && cfg.SkipHashCheck {
		skipHashCheck = true
	}
	if opts.Manifest {
		manifest, err := config.LoadManifest()
		if err != nil {
			ui.Fail("could not load manifest: %v", err)
			return nil, ci.fail()
		}
		ci.manifest = manifest
	}

	if opts.Dirs {
		if err := config.EnsureDirs(); err != nil {
			ui.Fail("%v", err)
			return nil, ci.fail()
		}
	}

	if opts.Shim {
		if err := syncWedge(ctx); err != nil {
			ui.Fail("%v", err)
			return nil, ci.fail()
		}
	}

	if opts.Registry || opts.GH {
		reg, err := config.LoadRegistry()
		if err != nil {
			ui.Fail("could not load the registry: %v", err)
			return nil, ci.fail()
		}
		ci.registry = reg
	}

	if opts.GH {
		conflicts := map[string]error{}
		for host, c := range ci.registry.Conflicts {
			conflicts[host] = c
		}
		ci.hosts = &provider.Hosts{Registry: ci.registry.Hosts, Conflicts: conflicts, Manifest: ci.manifest}
		router := provider.NewRouter(ci.hosts, map[string]provider.Provider{
			provider.GitHub: gh.New(),
			provider.GitLab: gitlab.New(),
		})
		ci.client = router
		ci.router = router
		manifest := ci.manifest
		if manifest == nil {
			manifest = &config.Manifest{}
		}
		ci.resolver = &resolve.Resolver{Router: router, Manifest: manifest, Registry: ci.registry, Workers: cfg.NumParallel}
	}

	return ci, nil
}

func (ci *cmdInit) fail() error {
	if ci.unlock != nil {
		ci.unlock()
	}
	return errSilent
}

func (ci *cmdInit) close() {
	if ci.unlock != nil {
		ci.unlock()
	}
}

func addSkipHashCheckFlag(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&skipHashCheck, "skip-hash-check", false, "Skip SHA256 hash verification")
}

func verifyDigest(digest, filePath string) error {
	algo, hex, ok := strings.Cut(digest, ":")
	if !ok || algo != "sha256" {
		return fmt.Errorf("unsupported digest format %q", digest)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != hex {
		return fmt.Errorf("got %s, want %s", got, hex)
	}
	return nil
}

func verifyAssetDigest(digest, assetPath string) error {
	if skipHashCheck || digest == "" {
		return nil
	}
	return verifyDigest(digest, assetPath)
}

// An asset its host publishes no checksum for stays installable.
func withChecksums(ctx context.Context, client provider.Provider, source string, rel provider.Release, chosens []provider.Asset) ([]provider.Asset, error) {
	if skipHashCheck {
		return chosens, nil
	}
	sums, err := client.Checksums(ctx, source, rel, chosens)
	if err != nil {
		return nil, fmt.Errorf("reading the release's checksums: %w", err)
	}
	out := slices.Clone(chosens)
	for i := range out {
		if sum, ok := sums[out[i].Name]; ok {
			out[i].Digest = "sha256:" + sum
		}
	}
	return out, nil
}

// addForceFlag lets a shim replace a file in the bin directory that gitbin did not stamp.
func addForceFlag(cmd *cobra.Command) {
	cmd.Flags().BoolP("force", "f", false, "Replace a file in the bin directory that is not a gitbin shim")
}

func addNameFormatFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVarP(&longNames, "long-names", "l", false, "Print names only, one per line")
	cmd.Flags().BoolVarP(&shortNames, "short-names", "s", false, "Print names only, space-separated on one line")
}

func saveManifest(manifest *config.Manifest) error {
	if err := config.SaveManifest(manifest); err != nil {
		ui.Fail("could not save manifest: %v", err)
		return errSilent
	}
	return nil
}

func printRateLimited(key string) {
	ui.Warn("%s: rate limited", key)
}

func printRateLimitSummary(checked, total, skipped int) {
	ui.Warn("checked %d/%d packages (%d skipped due to rate limiting)", checked, total, skipped)
}

func appendEntryRows(rows [][]string, prefix []string, p config.PackageEntry) [][]string {
	shimNames := make([]string, 0, len(p.Bin))
	for s := range p.Bin {
		shimNames = append(shimNames, s)
	}
	slices.Sort(shimNames)
	for _, shimName := range shimNames {
		rows = append(rows, append(append([]string(nil), prefix...), "bin", shimName))
	}
	fontNames := make([]string, 0, len(p.Font))
	for f := range p.Font {
		fontNames = append(fontNames, f)
	}
	slices.Sort(fontNames)
	for _, fontName := range fontNames {
		rows = append(rows, append(append([]string(nil), prefix...), "font", fontName))
	}
	return rows
}

// sameKeySetFold returns an old-to-new casing map when the key sets match ignoring case. Paths are case-sensitive on
// disk, so a casing-only rename must re-point the stored path, but carries the selection over without a reprompt.
func sameKeySetFold(newKeys, oldKeys []string) (recase map[string]string, ok bool) {
	if len(newKeys) != len(oldKeys) {
		return nil, false
	}
	byLower := make(map[string]string, len(newKeys))
	for _, k := range newKeys {
		byLower[strings.ToLower(k)] = k
	}
	recase = make(map[string]string, len(oldKeys))
	for _, old := range oldKeys {
		newKey, found := byLower[strings.ToLower(old)]
		if !found {
			return nil, false
		}
		recase[old] = newKey
	}
	return recase, true
}

// selectAndNameBins never reuses a prior shim name silently. It returns the shimName-to-binKey map, the declined bin
// keys, and skip when the user aborted the package.
func selectAndNameBins(bins []asset.BinCandidate, manifestKey, pkgName string, pinned bool, reserved map[string]string) (bin map[string]string, declined []string, skip bool, err error) {
	selected, selErr := asset.SelectBins(bins, pkgName)
	if errors.Is(selErr, asset.ErrSkip) {
		return nil, nil, true, nil
	}
	if selErr != nil {
		return nil, nil, false, selErr
	}
	if len(selected) == 0 {
		return nil, nil, true, nil
	}
	rawKeys := make([]string, len(selected))
	proposed := proposedShimNames(manifestKey, selected)
	for i, s := range selected {
		rawKeys[i] = s.Key()
	}
	shimNames := proposed
	if hasReservedConflict(proposed, reserved) || (!pinned && needsShimRenamePrompt(pkgName, selected)) {
		renamed, promptErr := asset.PromptBinNames(rawKeys, proposed, reserved, pkgName)
		if errors.Is(promptErr, asset.ErrSkip) {
			return nil, nil, true, nil
		}
		if promptErr != nil {
			return nil, nil, false, promptErr
		}
		if renamed != nil {
			shimNames = renamed
		}
	}
	bin = make(map[string]string, len(selected))
	for i, s := range selected {
		bin[shimNames[i]] = s.Key()
	}
	return bin, declinedKeys(binKeys(bins), bin), false, nil
}

// An empty selection is not a skip; skip is only an aborted conflict prompt.
func selectAndNameFonts(fonts []asset.FontCandidate, pkgName string, reserved map[string]string) (font map[string]string, declined []string, skip bool, err error) {
	selected, selErr := asset.SelectFonts(fonts, pkgName)
	if errors.Is(selErr, asset.ErrSkip) {
		return nil, nil, true, nil
	}
	if selErr != nil {
		return nil, nil, false, selErr
	}
	if len(selected) == 0 {
		return nil, declinedKeys(fontKeys(fonts), nil), false, nil
	}
	named, promptErr := asset.PromptFontNames(selected, reserved, pkgName)
	if errors.Is(promptErr, asset.ErrSkip) {
		return nil, nil, true, nil
	}
	if promptErr != nil {
		return nil, nil, false, promptErr
	}
	return named, declinedKeys(fontKeys(fonts), named), false, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sortedValues(m map[string]string) []string {
	vals := make([]string, 0, len(m))
	for _, v := range m {
		vals = append(vals, v)
	}
	slices.Sort(vals)
	return vals
}

func binKeys(bins []asset.BinCandidate) []string {
	keys := make([]string, len(bins))
	for i, b := range bins {
		keys[i] = b.Key()
	}
	return keys
}

func fontKeys(fonts []asset.FontCandidate) []string {
	keys := make([]string, len(fonts))
	for i, f := range fonts {
		keys[i] = f.Key()
	}
	return keys
}

func declinedKeys(discovered []string, selected map[string]string) []string {
	chosen := make(map[string]bool, len(selected))
	for _, k := range selected {
		chosen[k] = true
	}
	var declined []string
	for _, k := range discovered {
		if !chosen[k] {
			declined = append(declined, k)
		}
	}
	slices.Sort(declined)
	return declined
}

// assetDownload is flat so every asset of every package shares one bounded pool; nested per-package pools would
// compound the bound.
type assetDownload struct {
	pkgIdx                int
	source, tagName       string
	cacheDir, displayName string
	asset                 provider.Asset
}

func downloadAsset(ctx context.Context, client provider.Provider, source, tagName, assetName, dest, displayName string) error {
	ui.Out("%s: asset fetching [%s]...", displayName, assetName)
	return client.DownloadAsset(ctx, source, tagName, assetName, dest)
}

// An already-cached asset is skipped without a line. A package with any failed asset gets its first error.
func downloadAllAssets(ctx context.Context, client provider.Provider, downloads []assetDownload, numParallel int) map[int]error {
	tasks := make([]parallel.Task[int], 0, len(downloads))
	for _, d := range downloads {
		if _, err := os.Stat(filepath.Join(d.cacheDir, d.asset.Name)); !os.IsNotExist(err) {
			continue
		}
		tasks = append(tasks, parallel.Task[int]{
			Name: d.displayName + "/" + d.asset.Name,
			Run: func() (int, error) {
				return d.pkgIdx, downloadAsset(ctx, client, d.source, d.tagName, d.asset.Name, d.cacheDir, d.displayName)
			},
		})
	}
	errs := make(map[int]error)
	for _, res := range parallel.Run(ctx, tasks, numParallel) {
		if res.Err != nil {
			if _, ok := errs[res.Value]; !ok {
				errs[res.Value] = res.Err
			}
		}
	}
	return errs
}

// extractOverlay overlays the assets in order (last wins), each without the one dir an archive may wrap itself in.
func extractOverlay(dirs store.Dirs, extractKey, version, cacheDir, displayName string, chosens []provider.Asset) (extractResult, error) {
	pkgDir, err := dirs.VersionFile(extractKey)
	if err != nil {
		return extractResult{}, err
	}
	versionDir, err := dirs.VersionDir(extractKey, version)
	if err != nil {
		return extractResult{}, err
	}
	stage, err := dirs.StageDir(extractKey, version)
	if err != nil {
		return extractResult{}, err
	}
	if err := os.RemoveAll(stage); err != nil {
		return extractResult{}, err
	}
	if err := os.MkdirAll(stage, 0755); err != nil {
		return extractResult{}, err
	}
	fail := func(err error) (extractResult, error) {
		_ = os.RemoveAll(stage)
		return extractResult{}, err
	}

	for i, chosen := range chosens {
		assetPath := filepath.Join(cacheDir, chosen.Name)
		if err := verifyAssetDigest(chosen.Digest, assetPath); err != nil {
			return fail(fmt.Errorf("%s: %s: %w", displayName, chosen.Name, err))
		}
		part := filepath.Join(stage, fmt.Sprintf(".asset%d", i))
		if err := os.MkdirAll(part, 0755); err != nil {
			return fail(err)
		}
		if err := asset.ExtractPackage(cacheDir, chosen.Name, part); err != nil {
			return fail(err)
		}
		if err := overlay(unwrapped(part), stage); err != nil {
			return fail(err)
		}
		if err := os.RemoveAll(part); err != nil {
			return fail(err)
		}
	}

	return extractResult{
		pkgDir:     pkgDir,
		stageDir:   stage,
		versionDir: versionDir,
		bins:       asset.FindBins(stage),
		fonts:      asset.FindFonts(stage),
	}, nil
}

func unwrapped(dir string) string {
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) == 1 && entries[0].IsDir() {
		return filepath.Join(dir, entries[0].Name())
	}
	return dir
}

func overlay(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if fi, err := os.Lstat(to); err == nil && fi.IsDir() && e.IsDir() {
			if err := overlay(from, to); err != nil {
				return err
			}
			continue
		}
		if err := os.RemoveAll(to); err != nil {
			return err
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
	}
	return nil
}

// The order is the overlay order, kept for re-extraction.
func assetNames(chosens []provider.Asset) []string {
	names := make([]string, len(chosens))
	for i, c := range chosens {
		names[i] = c.Name
	}
	return names
}

func buildBatchItems(extracts map[string]config.PackageEntry, sources map[string]string, reg config.Registry) []provider.BatchItem {
	items := make([]provider.BatchItem, 0, len(extracts))
	for key, pkg := range extracts {
		if pkg.Pin == "fixed" {
			continue
		}
		pkgName, verStr, isPinned := config.ParseVersionSuffix(key)
		var c config.Constraint
		if isPinned {
			parsed, err := config.ParseConstraint(verStr)
			if err != nil {
				continue
			}
			c = parsed
		}
		items = append(items, provider.BatchItem{
			Key:    key,
			Source: sources[pkgName],
			Pin:    c,
			Spec:   reg.SpecFor(pkgName, sources[pkgName]),
		})
	}
	return items
}

func pkgBaseName(key string) string {
	name, _, _ := config.ParseVersionSuffix(key)
	return name
}

// canonicalKey resolves an alias or difference of case to the installed name, leaving the pin as typed.
func canonicalKey(arg string, manifest *config.Manifest, reg config.Registry) string {
	base, pin, pinned := config.ParseVersionSuffix(arg)
	base = config.CanonicalName(base, manifest, reg)
	if pinned {
		return base + "@" + pin
	}
	return base
}

// filterExtracts matches a full manifest key or its base name, whole: acting commands do exactly what they are told.
func filterExtracts(extracts map[string]config.PackageEntry, names []string) map[string]config.PackageEntry {
	if len(names) == 0 {
		return extracts
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	filtered := make(map[string]config.PackageEntry, len(want))
	for k, p := range extracts {
		base, _, _ := config.ParseVersionSuffix(k)
		if want[k] || want[base] {
			filtered[k] = p
		}
	}
	return filtered
}

// findExtracts keeps a package when some term starts a word of its key or an alias (config.WordStartsWith). Reading is
// wider than acting on purpose.
func findExtracts(extracts map[string]config.PackageEntry, terms []string, reg config.Registry) map[string]config.PackageEntry {
	if len(terms) == 0 {
		return extracts
	}
	found := make(map[string]config.PackageEntry)
	for k, p := range extracts {
		base, _, _ := config.ParseVersionSuffix(k)
		names := append([]string{k}, reg.AliasesOf(base)...)
		if slices.ContainsFunc(terms, func(term string) bool {
			return slices.ContainsFunc(names, func(name string) bool { return config.WordStartsWith(name, term) })
		}) {
			found[k] = p
		}
	}
	return found
}

// After a pointer hop, the assets are named by the tag they hang off, not the release's own.
func assetVersion(rel provider.Release) string { return config.NormalizeVersion(rel.DownloadTag()) }

func resolvePriorAsset(assets []provider.Asset, name, version string) (provider.Asset, bool) {
	if !asset.HasPlaceholder(name) {
		return asset.ResolveByHint(assets, name, version)
	}
	var found []provider.Asset
	for _, a := range assets {
		if asset.MatchTemplate(name, version, a.Name) {
			found = append(found, a)
		}
	}
	if len(found) != 1 {
		return provider.Asset{}, false
	}
	return found[0], true
}

func templatizeBins(bin map[string]string, version, pkgName string) map[string]string {
	if bin == nil {
		return nil
	}
	out := make(map[string]string, len(bin))
	for shim, key := range bin {
		out[shim] = asset.Templatize(key, version, pkgName)
	}
	return out
}

// A stored bin key is a template; a key whose template names none or several of found stays as it is.
func expandBinKeys(pkg config.PackageEntry, found []string, version string) (bin map[string]string, declined []string) {
	expand := func(key string) string {
		if !asset.HasPlaceholder(key) {
			return key
		}
		var hits []string
		for _, f := range found {
			if asset.MatchTemplate(key, version, f) {
				hits = append(hits, f)
			}
		}
		if len(hits) != 1 {
			return key
		}
		return hits[0]
	}
	bin = make(map[string]string, len(pkg.Bin))
	for shim, key := range pkg.Bin {
		bin[shim] = expand(key)
	}
	for _, key := range pkg.BinDeclined {
		declined = append(declined, expand(key))
	}
	return bin, declined
}
