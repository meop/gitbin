package asset

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/golie/ui"
	"github.com/meop/golie/vers"
)

var ErrSkip = ui.ErrSkip

var ErrNoCompatibleAsset = errors.New("no compatible assets found")

var osNames = map[string][]string{
	"android":  {"android"},
	"darwin":   {"darwin", "macos", "mac", "osx"},
	"ios":      {"ios", "ipados", "iphoneos"},
	"linux":    {"linux", "lin"},
	"tvos":     {"tvos"},
	"visionos": {"visionos", "xros"},
	"watchos":  {"watchos"},
	"windows":  {"windows", "win"},
}

// mobileOS builds also name the desktop system they derive from (x86_64-linux-android), but run only on their own.
var mobileOS = []string{"android", "ios", "tvos", "visionos", "watchos"}

var archNames = map[string][]string{
	"arm64": {"arm64", "aarch64"},
	"amd64": {"amd64", "x86_64", "x86-64", "x64"},
}

var toolPrefs = map[string][]string{
	"darwin":  {},
	"linux":   {"gnu", "musl"},
	"windows": {"msvc", "gnu"},
}

// "gnullvm" is the only GNU-family target for Windows ARM64, so it ranks as "gnu".
var toolSpellings = map[string][]string{
	"gnu": {"gnu", "gnullvm"},
}

func toolMentioned(lower, pref string) bool {
	spellings, ok := toolSpellings[pref]
	if !ok {
		spellings = []string{pref}
	}
	for _, s := range spellings {
		if hasDelimitedSubstring(lower, s) {
			return true
		}
	}
	return false
}

// Unix preference order; extPrefs reverses it for Windows.
var extValues = []string{
	"tar.gz", "tgz", "gz",
	"tar.xz", "txz", "xz",
	"tar.zst", "tzst", "zst",
	"tar.bz2", "tbz2", "bz2",
	"tar",
	"7z",
	"zip",
}

var extPrefs = map[string][]string{
	"darwin":  extValues,
	"linux":   extValues,
	"windows": reverseStrings(extValues),
}

func reverseStrings(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[len(s)-1-i] = v
	}
	return out
}

func isAlpha(b byte) bool {
	return b >= 'a' && b <= 'z'
}

// Only for secondaryScore's tie-break: a digit boundary is too loose for pkgName/OS/arch matching ("amd64codex" is not "codex").
func hasDelimitedSubstring(s, sub string) bool {
	if sub == "" {
		return false
	}
	for start := 0; ; {
		idx := strings.Index(s[start:], sub)
		if idx == -1 {
			return false
		}
		idx += start
		end := idx + len(sub)
		beforeOK := idx == 0 || !isAlpha(s[idx-1])
		afterOK := end == len(s) || !isAlpha(s[end])
		if beforeOK && afterOK {
			return true
		}
		start = idx + 1
	}
}

func Tokenize(name string) []string {
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return r == '-' || r == ' '
	})
}

func secondaryScore(name string) int {
	lower := strings.ToLower(name)
	goos := runtime.GOOS
	total := 0
	if prefs, ok := toolPrefs[goos]; ok && len(prefs) > 0 {
		n := len(prefs)
		mentioned := false
		for i := n - 1; i >= 0; i-- {
			if p := prefs[i]; p != "" && toolMentioned(lower, p) {
				total += 1 + (n - 1 - i)
				mentioned = true
			}
		}
		// a name with no toolchain is the release's default build, so it ranks above every named toolchain
		if !mentioned {
			total += n + 1
		}
	}
	if prefs, ok := extPrefs[goos]; ok {
		// Longest match, not a sum: "tar.gz" also ends in "gz".
		n := len(prefs)
		bestLen := -1
		bestWeight := 0
		for i, p := range prefs {
			if strings.HasSuffix(lower, "."+p) && len(p) > bestLen {
				bestLen = len(p)
				bestWeight = 1 + (n - 1 - i)
			}
		}
		total += bestWeight
	}
	return total
}

func stripAssetExt(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range extValues {
		if strings.HasSuffix(lower, "."+ext) {
			return lower[:len(lower)-len(ext)-1]
		}
	}
	return lower
}

func trimDigits(s string) string {
	start := 0
	for start < len(s) && s[start] >= '0' && s[start] <= '9' {
		start++
	}
	end := len(s)
	for end > start && s[end-1] >= '0' && s[end-1] <= '9' {
		end--
	}
	return s[start:end]
}

func tokenEquals(t, target string) bool {
	return target != "" && (t == target || trimDigits(t) == target)
}

func pkgTokenMatches(t string, pkgTokens []string) bool {
	for _, p := range pkgTokens {
		if tokenEquals(t, p) {
			return true
		}
	}
	return false
}

// Earlier aliases weigh more, being the canonical spelling. Alias lists never overlap across keys.
func matchAlias(t string, names map[string][]string) (key string, weight int, ok bool) {
	for k, aliases := range names {
		for i, alias := range aliases {
			if tokenEquals(t, alias) {
				return k, len(aliases) - i, true
			}
		}
	}
	return "", 0, false
}

func isKnownAliasToken(t string) bool {
	if _, _, ok := matchAlias(t, osNames); ok {
		return true
	}
	if _, _, ok := matchAlias(t, archNames); ok {
		return true
	}
	if _, _, ok := matchAlias(t, toolPrefs); ok {
		return true
	}
	if _, _, ok := matchAlias(t, toolSpellings); ok {
		return true
	}
	return false
}

// Stricter than vers.IsVersionToken: looseTokenize tries long spans, and a loose check would let
// "1.0-darwin-amd64" pass as one version.
func isStrictVersionToken(t string) bool {
	s := t
	if strings.HasPrefix(s, "v") || strings.HasPrefix(s, "V") {
		s = s[1:]
	}
	if s == "" || s[0] < '0' || s[0] > '9' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c != '.' && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func isTokenDelim(b byte) bool {
	return b == ' ' || b == '-' || b == '_' || b == '.'
}

func tokenBoundaries(name string) []int {
	bounds := make([]int, 0, 8)
	for i := 0; i < len(name); i++ {
		if isTokenDelim(name[i]) {
			bounds = append(bounds, i)
		}
	}
	return append(bounds, len(name))
}

// looseTokenize prefers, at each position, the longest span bounded by any delimiter that is a known token, so a
// compound alias survives whichever delimiters border it ("bottom_x86_64-pc-windows-msvc", "claude-win32_x64.zip").
func looseTokenize(name, pkgName string) []string {
	spans := looseSpans(name, pkgName)
	out := make([]string, len(spans))
	for i, sp := range spans {
		out[i] = name[sp[0]:sp[1]]
	}
	return out
}

func looseSpans(name, pkgName string) [][2]int {
	pkgTokens := Tokenize(pkgName)
	bounds := tokenBoundaries(name)
	var out [][2]int
	pos := 0
	for pos < len(name) {
		next := -1
		for _, b := range slices.Backward(bounds) {
			if b <= pos {
				break
			}
			cand := name[pos:b]
			if pkgTokenMatches(cand, pkgTokens) || isStrictVersionToken(cand) || isKnownAliasToken(cand) {
				next = b
				break
			}
		}
		if next == -1 {
			next = len(name)
			for _, b := range bounds {
				if b > pos {
					next = b
					break
				}
			}
		}
		out = append(out, [2]int{pos, next})
		pos = next
		if pos < len(name) && isTokenDelim(name[pos]) {
			pos++
		}
	}
	return out
}

func nonHostSum(scores map[string]int, hostKey string) int {
	sum := 0
	for key, s := range scores {
		if key != hostKey {
			sum += s
		}
	}
	return sum
}

type scoreResult struct {
	hasNeg     bool
	nameMatch  bool
	osMatch    bool
	archMatch  bool
	osWeight   int // tie-break only
	archWeight int // tie-break only
	osWrong    int // tie-break only
	archWrong  int // tie-break only
	extra      int // tie-break only
}

func scoreAsset(name, pkgName string) scoreResult {
	return scoreAssetForHost(name, pkgName, runtime.GOOS, runtime.GOARCH)
}

func scoreAssetForHost(name, pkgName, goos, goarch string) scoreResult {
	lower := strings.ToLower(stripAssetExt(name))
	pkg := strings.ToLower(pkgName)
	pkgTokens := Tokenize(pkg)

	var r scoreResult
	osKeys := make(map[string]int)
	archKeys := make(map[string]int)
	extra := make(map[string]bool)

	for _, t := range looseTokenize(lower, pkg) {
		switch {
		case pkg != "" && pkgTokenMatches(t, pkgTokens):
			r.nameMatch = true
		case isStrictVersionToken(t):
		default:
			if key, w, ok := matchAlias(t, osNames); ok {
				if w > osKeys[key] {
					osKeys[key] = w
				}
			} else if key, w, ok := matchAlias(t, archNames); ok {
				if w > archKeys[key] {
					archKeys[key] = w
				}
			} else if _, _, ok := matchAlias(t, toolPrefs); ok {
			} else {
				extra[t] = true
			}
		}
	}

	r.osWeight = osKeys[goos]
	r.archWeight = archKeys[goarch]
	r.extra = len(extra)

	// An unlisted GOOS/GOARCH matches when nothing claims a specific platform.
	if _, listed := osNames[goos]; listed {
		r.osMatch = osKeys[goos] > 0
	} else {
		r.osMatch = len(osKeys) == 0
	}
	if _, listed := archNames[goarch]; listed {
		r.archMatch = archKeys[goarch] > 0
	} else {
		r.archMatch = len(archKeys) == 0
	}

	r.osWrong = nonHostSum(osKeys, goos)
	r.archWrong = nonHostSum(archKeys, goarch)
	if !r.osMatch && r.osWrong > 0 {
		r.hasNeg = true
	}
	if !r.archMatch && r.archWrong > 0 {
		r.hasNeg = true
	}
	if hasUnknownExt(strings.ToLower(name)) {
		r.hasNeg = true
	}
	for _, mobile := range mobileOS {
		if goos != mobile && osKeys[mobile] > 0 {
			r.hasNeg = true
		}
	}

	return r
}

// Checksum sidecars have no recognized extension, which keeps them from tying with their target.
func hasRecognizedExt(lower string) bool {
	for _, ext := range extValues {
		if strings.HasSuffix(lower, "."+ext) {
			return true
		}
	}
	return strings.HasSuffix(lower, ".exe")
}

// a digit-led segment is a version fragment, not an extension
func hasUnknownExt(lower string) bool {
	i := strings.LastIndexByte(lower, '.')
	if i < 0 || i == len(lower)-1 {
		return false
	}
	if c := lower[i+1]; c < 'a' || c > 'z' {
		return false
	}
	return !hasRecognizedExt(lower)
}

type AssetCandidates struct {
	Chosen     provider.Asset
	Compatible []provider.Asset
	Hidden     []provider.Asset
	All        []provider.Asset
}

func SelectAssetAuto(assets []provider.Asset, cfg *config.Settings, hint, pkgName string) (AssetCandidates, error) {
	if len(assets) == 0 {
		return AssetCandidates{}, ErrNoCompatibleAsset
	}
	candidates := assets

	if hint != "" {
		// With no target version, only an exact token match can succeed, never a version bump.
		if chosen, ok := matchByHint(candidates, hint, ""); ok {
			return AssetCandidates{Chosen: chosen, All: candidates}, nil
		}
	}

	// active is flat (each dimension 0 or 1) so no dimension outweighs another: weighting alias strength into it would let a
	// sibling with a better-spelled arch alias outscore and exclude the real binary. The rest only orders within a tie.
	type candidateScore struct {
		asset       provider.Asset
		active      int
		other       int
		aliasWeight int
		wrongCount  int
		hasNeg      bool
		osMatch     bool
		archMatch   bool
	}
	all := make([]candidateScore, 0, len(candidates))
	for _, a := range candidates {
		lower := strings.ToLower(a.Name)
		sr := scoreAsset(a.Name, pkgName)
		active := 0
		if sr.nameMatch {
			active++
		}
		if sr.osMatch {
			active++
		}
		if sr.archMatch {
			active++
		}
		if hasRecognizedExt(lower) {
			active++
		}
		all = append(all, candidateScore{
			asset: a, active: active, other: sr.extra,
			aliasWeight: sr.osWeight + sr.archWeight,
			wrongCount:  sr.osWrong + sr.archWrong,
			hasNeg:      sr.hasNeg, osMatch: sr.osMatch, archMatch: sr.archMatch,
		})
	}

	// Nothing scored and nothing claimed a platform: report nothing rather than the whole release.
	informative := false
	for _, c := range all {
		if c.active > 0 || c.wrongCount > 0 {
			informative = true
			break
		}
	}
	if len(all) > 0 && !informative {
		return AssetCandidates{}, ErrNoCompatibleAsset
	}

	var compatible, hidden []candidateScore
	for _, c := range all {
		if c.hasNeg {
			hidden = append(hidden, c)
		} else {
			compatible = append(compatible, c)
		}
	}

	// Only assets tied for the best active score are contenders; checksum sidecars and source tarballs below them are dropped
	// rather than shown under "show more".
	maxActive := 0
	for _, c := range compatible {
		if c.active > maxActive {
			maxActive = c.active
		}
	}

	var short []candidateScore
	for _, c := range compatible {
		if c.active == maxActive {
			short = append(short, c)
		}
	}

	slices.SortStableFunc(short, func(a, b candidateScore) int {
		if d := a.other - b.other; d != 0 {
			return d
		}
		if d := b.aliasWeight - a.aliasWeight; d != 0 {
			return d
		}
		if d := secondaryScore(b.asset.Name) - secondaryScore(a.asset.Name); d != 0 {
			return d
		}
		return strings.Compare(stripAssetExt(a.asset.Name), stripAssetExt(b.asset.Name))
	})

	seen := make(map[string]bool, len(short))
	deduped := short[:0]
	for _, c := range short {
		base := stripAssetExt(c.asset.Name)
		if seen[base] {
			hidden = append(hidden, c)
		} else {
			seen[base] = true
			deduped = append(deduped, c)
		}
	}
	short = deduped

	if len(short) == 1 && short[0].osMatch && short[0].archMatch {
		return AssetCandidates{Chosen: short[0].asset, All: candidates}, nil
	}

	slices.SortStableFunc(hidden, func(a, b candidateScore) int {
		if d := b.active - a.active; d != 0 {
			return d
		}
		if d := a.wrongCount - b.wrongCount; d != 0 {
			return d
		}
		if d := a.other - b.other; d != 0 {
			return d
		}
		if d := b.aliasWeight - a.aliasWeight; d != 0 {
			return d
		}
		if d := secondaryScore(b.asset.Name) - secondaryScore(a.asset.Name); d != 0 {
			return d
		}
		return strings.Compare(stripAssetExt(a.asset.Name), stripAssetExt(b.asset.Name))
	})

	var shortAssets []provider.Asset
	for _, c := range short {
		shortAssets = append(shortAssets, c.asset)
	}
	var hiddenAssets []provider.Asset
	for _, c := range hidden {
		hiddenAssets = append(hiddenAssets, c.asset)
	}

	return AssetCandidates{Compatible: shortAssets, Hidden: hiddenAssets, All: candidates}, nil
}

func PromptFromCandidates(ac AssetCandidates, label string) (provider.Asset, error) {
	if ac.Chosen.Name != "" {
		return ac.Chosen, nil
	}
	// Without a terminal the one fitting asset is taken even with others hidden, since nobody can ask for them.
	if len(ac.Compatible) == 1 && (len(ac.Hidden) == 0 || Unattended()) {
		return ac.Compatible[0], nil
	}
	if Unattended() {
		return provider.Asset{}, noChoice(label, "several assets fit", assetNames(ac.Compatible, ac.Hidden))
	}
	// The Prompt bracket spans any show-more expansion, so the inner helpers have no Break of their own.
	return ui.Prompt(func() (provider.Asset, error) {
		return promptWithShowMore(ac.Compatible, ac.Hidden, label)
	})
}

func assetNames(compatible, hidden []provider.Asset) []string {
	list := compatible
	if len(list) == 0 {
		list = hidden
	}
	names := make([]string, len(list))
	for i, a := range list {
		names[i] = a.Name
	}
	return names
}

func assetItems(assets []provider.Asset) []string {
	items := make([]string, len(assets))
	for i, a := range assets {
		items[i] = fmt.Sprintf("%s (%s)", a.Name, ui.Bytes(a.Size))
	}
	return items
}

func promptWithShowMore(compatible, hidden []provider.Asset, label string) (provider.Asset, error) {
	items := assetItems(compatible)
	showMoreIdx := -1
	if len(hidden) > 0 {
		showMoreIdx = len(compatible) + 1
		items = append(items, fmt.Sprintf("show more (%d more)", len(hidden)))
	}
	ui.Menu(label, "choose asset:", items)
	idx, err := readSingle()
	if err != nil {
		return provider.Asset{}, err
	}
	if showMoreIdx > 0 && idx == showMoreIdx {
		return PromptSelect("choose asset:", append(compatible, hidden...), label)
	}
	if idx < 1 || idx > len(compatible) {
		return provider.Asset{}, fmt.Errorf("invalid selection")
	}
	return compatible[idx-1], nil
}

func PromptSelect(msg string, assets []provider.Asset, label string) (provider.Asset, error) {
	ui.Menu(label, msg, assetItems(assets))
	idx, err := readSingle()
	if err != nil {
		return provider.Asset{}, err
	}
	if idx < 1 || idx > len(assets) {
		return provider.Asset{}, fmt.Errorf("invalid selection")
	}
	return assets[idx-1], nil
}

// PromptAssetsMulti returns the unambiguous asset, or lets the user pick one or more.
func PromptAssetsMulti(ac AssetCandidates, label string) ([]provider.Asset, error) {
	if ac.Chosen.Name != "" {
		return []provider.Asset{ac.Chosen}, nil
	}
	// Without a terminal the one fitting asset is taken even with others hidden, since nobody can ask for them.
	if len(ac.Compatible) == 1 && (len(ac.Hidden) == 0 || Unattended()) {
		return ac.Compatible, nil
	}
	if Unattended() {
		return nil, noChoice(label, "several assets fit", assetNames(ac.Compatible, ac.Hidden))
	}
	return ui.Prompt(func() ([]provider.Asset, error) {
		return promptMultiWithShowMore(ac.Compatible, ac.Hidden, label)
	})
}

func promptMultiWithShowMore(compatible, hidden []provider.Asset, label string) ([]provider.Asset, error) {
	items := assetItems(compatible)
	showMoreIdx := -1
	if len(hidden) > 0 {
		showMoreIdx = len(compatible) + 1
		items = append(items, fmt.Sprintf("show more (%d more)", len(hidden)))
	}
	ui.Menu(label, "choose asset(s):", items)
	maxIdx := len(compatible)
	if showMoreIdx > 0 {
		maxIdx = showMoreIdx
	}
	indices, err := readMultiFirstWithShowMore(len(compatible), maxIdx)
	if err != nil {
		return nil, err
	}
	for _, idx := range indices {
		if showMoreIdx > 0 && idx == showMoreIdx {
			return promptMultiAll(append(compatible, hidden...), label)
		}
	}
	var selected []provider.Asset
	for _, idx := range indices {
		if idx >= 1 && idx <= len(compatible) {
			selected = append(selected, compatible[idx-1])
		}
	}
	if len(selected) == 0 {
		return nil, ErrSkip
	}
	return selected, nil
}

func promptMultiAll(all []provider.Asset, label string) ([]provider.Asset, error) {
	ui.Menu(label, "choose asset(s):", assetItems(all))
	indices, err := readMultiFirst(len(all))
	if err != nil {
		return nil, err
	}
	var selected []provider.Asset
	for _, idx := range indices {
		selected = append(selected, all[idx-1])
	}
	return selected, nil
}

// ResolveByHint reports the asset uniquely matching hint (a previously selected asset name) in a release normalized to
// newVersion. It never falls back to platform scoring, so a hit means the same asset carried over.
func ResolveByHint(assets []provider.Asset, hint, newVersion string) (provider.Asset, bool) {
	return matchByHint(assets, hint, newVersion)
}

func matchByHint(candidates []provider.Asset, hint, newVersion string) (provider.Asset, bool) {
	hintTokens := Tokenize(hint)
	if len(hintTokens) == 0 {
		return provider.Asset{}, false
	}

	var match provider.Asset
	matchCount := 0
	for _, a := range candidates {
		if tokensMatch(hintTokens, Tokenize(a.Name), newVersion) {
			match = a
			matchCount++
		}
	}
	if matchCount == 1 {
		return match, true
	}
	return provider.Asset{}, false
}

// tokensMatch allows, order-independently, at most one differing token pair, and only when it is the version bump.
func tokensMatch(a, b []string, newVersion string) bool {
	if len(a) != len(b) {
		return false
	}
	leftoverA, leftoverB := multisetDiff(a, b)
	switch len(leftoverA) {
	case 0:
		return true
	case 1:
		return isVersionBump(leftoverA[0], leftoverB[0], newVersion)
	default:
		return false
	}
}

func multisetDiff(a, b []string) (leftoverA, leftoverB []string) {
	counts := make(map[string]int, len(a))
	for _, t := range a {
		counts[t]++
	}
	for _, t := range b {
		if counts[t] > 0 {
			counts[t]--
			continue
		}
		leftoverB = append(leftoverB, t)
	}
	for t, n := range counts {
		for range n {
			leftoverA = append(leftoverA, t)
		}
	}
	return leftoverA, leftoverB
}

// A differing number that is not newVersion is a packaging inconsistency, not a bump to guess past.
func isVersionBump(oldTok, newTok, newVersion string) bool {
	oldJunkA, oldVer, oldJunkB, ok := vers.SplitJunk(oldTok)
	if !ok {
		return false
	}
	newJunkA, newVer, newJunkB, ok := vers.SplitJunk(newTok)
	if !ok {
		return false
	}
	if oldJunkA != newJunkA || oldJunkB != newJunkB || oldVer == newVer {
		return false
	}
	return newVer == newVersion
}
