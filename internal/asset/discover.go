package asset

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/meop/golie/ui"
)

// BinCandidate is a discovered executable inside an extracted package dir.
type BinCandidate struct {
	BinDir  string // always slash-separated
	BinName string
}

// Key is the candidate's manifest key: BinDir/BinName, or BinName at the root.
func (c BinCandidate) Key() string {
	if c.BinDir == "" {
		return c.BinName
	}
	return c.BinDir + "/" + c.BinName
}

// FindBins returns every executable in pkgDir: root, bin/, and one level of subdirs and their bin/. Shared libraries
// are excluded. Ranking is left to selection, so suites whose binaries don't echo the package name are never dropped.
func FindBins(pkgDir string) []BinCandidate {
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var bins []BinCandidate

	collect := func(dir, rel string) {
		dirEntries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range dirEntries {
			if e.IsDir() {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if seen[path] || !isBinaryFile(path) {
				continue
			}
			seen[path] = true
			ensureExecutable(path)
			bins = append(bins, BinCandidate{BinDir: filepath.ToSlash(rel), BinName: e.Name()})
		}
	}

	for _, rel := range []string{"", "bin"} {
		collect(filepath.Join(pkgDir, rel), rel)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		for _, rel := range []string{e.Name(), filepath.Join(e.Name(), "bin")} {
			collect(filepath.Join(pkgDir, rel), rel)
		}
	}
	return bins
}

// nameStem stops at the first separator, which is usually repo-name punctuation absent from binary names ("llama.cpp"
// is "llama"). An empty stem disables ranking.
func nameStem(name string) string {
	s := strings.ToLower(name)
	for i, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return s[:i]
		}
	}
	return s
}

// A delimiter after the stem ("llama-cli" under "llama") means a distinct sibling tool, so only an undelimited suffix
// ("uv" to uvx) is preferred.
func rankBins(bins []BinCandidate, name string) (preferred, hidden []BinCandidate) {
	stem := nameStem(name)
	if stem == "" {
		return bins, nil
	}
	for _, b := range bins {
		base := strings.ToLower(strings.TrimSuffix(b.BinName, ".exe"))
		if strings.HasPrefix(base, stem) && (len(base) == len(stem) || !isTokenDelim(base[len(stem)])) {
			preferred = append(preferred, b)
		} else {
			hidden = append(hidden, b)
		}
	}
	return preferred, hidden
}

// PromptBinNames shows proposed shim names and lets the user rename them. Entries reserved by another package or
// duplicated are always renamed.
func PromptBinNames(binKeys, proposed []string, reserved map[string]string, label string) ([]string, error) {
	return promptNameConflicts(binKeys, proposed, reserved, label, "bin name(s)", "bin conflicts — rename required:")
}

// label prefixes the header with the owning package, since the prompt can interrupt a progress stream.
func promptNameConflicts(keys, proposed []string, reserved map[string]string, label, headerOK, headerConflict string) ([]string, error) {
	result := make([]string, len(proposed))
	copy(result, proposed)

	conflicts := make([]bool, len(result))
	anyConflict := false
	seen := make(map[string]bool, len(result))
	for i, name := range result {
		if _, inReserved := reserved[name]; inReserved {
			conflicts[i] = true
			anyConflict = true
		} else if seen[name] {
			conflicts[i] = true
			anyConflict = true
		} else {
			seen[name] = true
		}
	}

	if Unattended() {
		if !anyConflict {
			return result, nil
		}
		var clash []string
		for i, c := range conflicts {
			if c {
				clash = append(clash, result[i])
			}
		}
		return nil, fmt.Errorf("%s: %s taken, and nobody to ask for another: %s", label, headerOK, strings.Join(clash, ", "))
	}

	header := headerOK
	if anyConflict {
		header = headerConflict
	}
	items := make([]string, len(result))
	for i, name := range result {
		entry := name + fmt.Sprintf(" [%s]", keys[i])
		if owner, ok := reserved[name]; ok {
			entry += fmt.Sprintf("  ! already used by %s", owner)
		} else if conflicts[i] {
			entry += "  ! duplicate"
		}
		items[i] = entry
	}

	return ui.Prompt(func() ([]string, error) {
		ui.Menu(label, header, items)

		var toRename []int
		if anyConflict {
			for i, c := range conflicts {
				if c {
					toRename = append(toRename, i+1)
				}
			}
			nonConflictCount := len(proposed) - len(toRename)
			if nonConflictCount > 0 {
				additional, err := readMultiOptional("to also rename", len(proposed))
				if err != nil {
					return nil, ErrSkip
				}
				if additional != nil {
					inToRename := make(map[int]bool, len(toRename))
					for _, idx := range toRename {
						inToRename[idx] = true
					}
					for _, idx := range additional {
						if !inToRename[idx] {
							toRename = append(toRename, idx)
							inToRename[idx] = true
						}
					}
					slices.Sort(toRename)
				}
			}
		} else {
			optional, err := readMultiOptional("to rename", len(proposed))
			if err != nil {
				return nil, ErrSkip
			}
			toRename = optional
		}

		renamingIdx := make(map[int]bool, len(toRename))
		for _, idx := range toRename {
			renamingIdx[idx-1] = true
		}
		taken := make(map[string]bool, len(reserved)+len(result))
		for name := range reserved {
			taken[name] = true
		}
		for i, name := range result {
			if !renamingIdx[i] {
				taken[name] = true
			}
		}

		for _, idx := range toRename {
			var extra string
			if conflicts[idx-1] {
				extra = fmt.Sprintf(" %s [%s] (required due to conflict)", result[idx-1], keys[idx-1])
			} else {
				extra = fmt.Sprintf(" %s [%s]", result[idx-1], keys[idx-1])
			}
			name := collectNewName(extra, taken)
			if name == "" {
				if conflicts[idx-1] {
					return nil, ErrSkip
				}
				taken[result[idx-1]] = true
				continue
			}
			result[idx-1] = name
			taken[name] = true
		}

		return result, nil
	})
}

func collectNewName(extra string, taken map[string]bool) string {
	for {
		name := ui.ReadLine(fmt.Sprintf("  rename%s: ", extra))
		if name == "" {
			return ""
		}
		if taken[name] {
			ui.Out("  %q is already taken, choose another", name)
			continue
		}
		return name
	}
}

type selectCandidate interface {
	Key() string
	label() string
}

// selectItems is a fresh selection only: when it prompts, no prior choice is ever reused silently.
func selectItems[C selectCandidate](candidates []C, label, noun string) ([]C, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	if len(candidates) == 1 {
		return candidates, nil
	}
	items := make([]string, len(candidates))
	for i, c := range candidates {
		items[i] = c.label()
		if c.Key() != c.label() {
			items[i] += fmt.Sprintf(" [%s]", c.Key())
		}
	}
	if Unattended() {
		return nil, noChoice(label, "several "+noun+" fit", items)
	}
	return ui.Prompt(func() ([]C, error) {
		ui.Menu(label, "choose "+noun, items)
		indices, err := readMultiAll(len(candidates))
		if err != nil {
			return nil, err
		}
		var selected []C
		for _, idx := range indices {
			selected = append(selected, candidates[idx-1])
		}
		return selected, nil
	})
}

// SelectBins picks which discovered bins to shim, showing the rankBins preferred first and the rest behind "show more".
// It is a fresh selection only.
func SelectBins(candidates []BinCandidate, label string) ([]BinCandidate, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	if len(candidates) == 1 {
		return candidates, nil
	}
	if Unattended() {
		return nil, noChoice(label, "several executables fit", binItems(candidates))
	}
	preferred, hidden := rankBins(candidates, label)
	return ui.Prompt(func() ([]BinCandidate, error) {
		return promptBinsWithShowMore(preferred, hidden, label)
	})
}

func binItems(bins []BinCandidate) []string {
	items := make([]string, len(bins))
	for i, b := range bins {
		items[i] = b.BinName
		if b.Key() != b.BinName {
			items[i] += fmt.Sprintf(" [%s]", b.Key())
		}
	}
	return items
}

func promptBinsWithShowMore(preferred, hidden []BinCandidate, label string) ([]BinCandidate, error) {
	items := binItems(preferred)
	showMoreIdx := -1
	if len(hidden) > 0 {
		showMoreIdx = len(preferred) + 1
		items = append(items, fmt.Sprintf("show more (%d more)", len(hidden)))
	}
	ui.Menu(label, "choose bin(s)", items)
	maxIdx := len(preferred)
	if showMoreIdx > 0 {
		maxIdx = showMoreIdx
	}
	indices, err := readMultiAllShowMore(len(preferred), maxIdx)
	if err != nil {
		return nil, err
	}
	for _, idx := range indices {
		if showMoreIdx > 0 && idx == showMoreIdx {
			return promptBinsAll(append(preferred, hidden...), label)
		}
	}
	return pickBins(preferred, indices)
}

func promptBinsAll(bins []BinCandidate, label string) ([]BinCandidate, error) {
	ui.Menu(label, "choose bin(s)", binItems(bins))
	indices, err := readMultiAll(len(bins))
	if err != nil {
		return nil, err
	}
	return pickBins(bins, indices)
}

func pickBins(bins []BinCandidate, indices []int) ([]BinCandidate, error) {
	var selected []BinCandidate
	for _, idx := range indices {
		if idx >= 1 && idx <= len(bins) {
			selected = append(selected, bins[idx-1])
		}
	}
	if len(selected) == 0 {
		return nil, ErrSkip
	}
	return selected, nil
}

func parseMultiSelect(input string, max int) ([]int, error) {
	if strings.TrimSpace(input) == "" {
		all := make([]int, max)
		for i := range all {
			all[i] = i + 1
		}
		return all, nil
	}

	seen := map[int]bool{}
	var result []int

	parts := strings.FieldsFunc(input, func(r rune) bool { return r == ',' || r == ' ' })
	for _, part := range parts {
		if strings.Contains(part, "-") {
			halves := strings.SplitN(part, "-", 2)
			from, e1 := strconv.Atoi(halves[0])
			to, e2 := strconv.Atoi(halves[1])
			if e1 != nil || e2 != nil || from < 1 || to > max || from > to {
				return nil, fmt.Errorf("invalid selection %q", part)
			}
			for i := from; i <= to; i++ {
				if !seen[i] {
					seen[i] = true
					result = append(result, i)
				}
			}
		} else {
			n, err := strconv.Atoi(part)
			if err != nil || n < 0 || n > max {
				return nil, fmt.Errorf("invalid selection %q", part)
			}
			if n == 0 {
				return nil, nil
			}
			if !seen[n] {
				seen[n] = true
				result = append(result, n)
			}
		}
	}

	slices.Sort(result)
	return result, nil
}

func isBinaryFile(path string) bool {
	lower := strings.ToLower(path)
	switch runtime.GOOS {
	case "windows":
		return strings.HasSuffix(lower, ".exe")
	case "darwin":
		if strings.HasSuffix(lower, ".dylib") {
			return false
		}
		return hasMachOMagic(path)
	default:
		// Shared objects are ELF too.
		if strings.HasSuffix(lower, ".so") || strings.Contains(lower, ".so.") {
			return false
		}
		return hasELFMagic(path)
	}
}

func readMagicBytes(path string) ([4]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return [4]byte{}, false
	}
	var b [4]byte
	_, err = io.ReadFull(f, b[:])
	_ = f.Close()
	return b, err == nil
}

func hasELFMagic(path string) bool {
	b, ok := readMagicBytes(path)
	return ok && b[0] == 0x7f && b[1] == 'E' && b[2] == 'L' && b[3] == 'F'
}

func hasMachOMagic(path string) bool {
	b, ok := readMagicBytes(path)
	return ok && ((b[0] == 0xca && b[1] == 0xfe && b[2] == 0xba && b[3] == 0xbe) ||
		(b[0] == 0xce && b[1] == 0xfa && b[2] == 0xed && b[3] == 0xfe) ||
		(b[0] == 0xcf && b[1] == 0xfa && b[2] == 0xed && b[3] == 0xfe) ||
		(b[0] == 0xfe && b[1] == 0xed && b[2] == 0xfa && (b[3] == 0xce || b[3] == 0xcf)))
}

// FontCandidate is a discovered font file inside an extracted package dir.
type FontCandidate struct {
	FontDir  string
	FontName string
}

func (c FontCandidate) label() string { return c.FontName }

func (c FontCandidate) Key() string {
	if c.FontDir == "" {
		return c.FontName
	}
	return c.FontDir + "/" + c.FontName
}

var fontSuffixes = []string{".ttf", ".otf", ".woff", ".woff2"}

// FindFonts returns all font files under pkgDir.
func FindFonts(pkgDir string) []FontCandidate {
	var matches []FontCandidate
	_ = filepath.WalkDir(pkgDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		baseLower := strings.ToLower(d.Name())
		hasFontExt := false
		for _, suf := range fontSuffixes {
			if strings.HasSuffix(baseLower, suf) {
				hasFontExt = true
				break
			}
		}
		if !hasFontExt {
			return nil
		}
		rel, err := filepath.Rel(pkgDir, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir == "." {
			dir = ""
		}
		matches = append(matches, FontCandidate{FontDir: dir, FontName: d.Name()})
		return nil
	})
	return matches
}

// DeriveFontName returns a default install name for a font file.
func DeriveFontName(filename string) string {
	name := strings.TrimSuffix(filename, filepath.Ext(filename))
	return strings.ToLower(strings.ReplaceAll(name, " ", "-"))
}

// PromptFontNames derives names for the selected fonts and lets the user rename them, always renaming any reserved by
// another package. It returns fontName to font file path.
func PromptFontNames(selected []FontCandidate, reserved map[string]string, label string) (map[string]string, error) {
	if len(selected) == 0 {
		return nil, nil
	}
	names := make([]string, len(selected))
	seen := map[string]int{}
	for i, c := range selected {
		base := DeriveFontName(c.FontName)
		if n, ok := seen[base]; ok {
			seen[base] = n + 1
			names[i] = fmt.Sprintf("%s-%d", base, n+1)
		} else {
			seen[base] = 1
			names[i] = base
		}
	}
	keys := make([]string, len(selected))
	for i, c := range selected {
		keys[i] = c.Key()
	}
	renamed, err := promptNameConflicts(keys, names, reserved, label, "font name(s)", "font name conflicts — rename required:")
	if err != nil {
		return nil, err
	}
	result := make(map[string]string, len(selected))
	for i, c := range selected {
		result[renamed[i]] = c.Key()
	}
	return result, nil
}

func SelectFonts(candidates []FontCandidate, label string) ([]FontCandidate, error) {
	return selectItems(candidates, label, "font(s)")
}

func ensureExecutable(path string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	if info.Mode()&0111 == 0 {
		_ = os.Chmod(path, info.Mode()|0755)
	}
}
