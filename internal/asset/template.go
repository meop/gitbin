package asset

import (
	"path"
	"runtime"
	"slices"
	"sort"
	"strings"
)

// The manifest keeps an asset's name and a bin's path with these placeholders, so a sync finds the same asset in the
// next release by name rather than by guessing.
const (
	versionToken = "{version}"
	osToken      = "{os}"
	archToken    = "{arch}"
)

// HasPlaceholder reports whether s is a template Templatize made.
func HasPlaceholder(s string) bool {
	return strings.Contains(s, versionToken) || strings.Contains(s, osToken) || strings.Contains(s, archToken)
}

// Templatize replaces the release's version (after any "v") and the host's os and arch in name, a file name or path,
// with {version}, {os} and {arch}. A result MatchTemplate cannot give back returns name unchanged.
func Templatize(name, version, pkgName string) string {
	segs := strings.Split(name, "/")
	for i, seg := range segs {
		segs[i] = templatizeSegment(seg, version, pkgName)
	}
	out := strings.Join(segs, "/")
	if out == name || !MatchTemplate(out, version, name) {
		return name
	}
	return out
}

// TemplatizeAll is Templatize of each of names.
func TemplatizeAll(names []string, version, pkgName string) []string {
	if names == nil {
		return nil
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = Templatize(n, version, pkgName)
	}
	return out
}

type replacement struct {
	start, end int
	with       string
}

func templatizeSegment(seg, version, pkgName string) string {
	lower := strings.ToLower(seg)
	if len(lower) != len(seg) {
		return seg
	}
	var reps []replacement
	osSpell, archSpell := hostSpellings()
	for _, sp := range looseSpans(lower, strings.ToLower(pkgName)) {
		switch tok := lower[sp[0]:sp[1]]; {
		case slices.Contains(osSpell, tok):
			reps = append(reps, replacement{sp[0], sp[1], osToken})
		case slices.Contains(archSpell, tok):
			reps = append(reps, replacement{sp[0], sp[1], archToken})
		}
	}
	reps = append(reps, versionSpans(lower, strings.ToLower(version))...)
	sort.Slice(reps, func(i, j int) bool { return reps[i].start < reps[j].start })
	var b strings.Builder
	at := 0
	for _, r := range reps {
		if r.start < at {
			continue
		}
		b.WriteString(seg[at:r.start])
		b.WriteString(r.with)
		at = r.end
	}
	b.WriteString(seg[at:])
	return b.String()
}

// versionSpans are where s has version as a whole number, not part of a longer one.
func versionSpans(s, version string) []replacement {
	if version == "" {
		return nil
	}
	var out []replacement
	for from := 0; ; {
		i := strings.Index(s[from:], version)
		if i < 0 {
			return out
		}
		start := from + i
		end := start + len(version)
		from = end
		if start > 0 && (isDigitByte(s[start-1]) || s[start-1] == '.') {
			continue
		}
		if end < len(s) && (isDigitByte(s[end]) || s[end] == '.' && end+1 < len(s) && isDigitByte(s[end+1])) {
			continue
		}
		out = append(out, replacement{start, end, versionToken})
	}
}

func isDigitByte(b byte) bool { return b >= '0' && b <= '9' }

// MatchTemplate reports whether name is what tmpl names for this host at version, any spelling of the host's os and
// arch and any case.
func MatchTemplate(tmpl, version, name string) bool {
	return slices.Contains(expansions(tmpl, version), strings.ToLower(name))
}

func expansions(tmpl, version string) []string {
	base := strings.ReplaceAll(strings.ToLower(tmpl), versionToken, strings.ToLower(version))
	osSpell, archSpell := hostSpellings()
	var out []string
	for _, o := range osSpell {
		for _, a := range archSpell {
			out = append(out, strings.NewReplacer(osToken, o, archToken, a).Replace(base))
		}
	}
	return out
}

// a system the matcher does not know is spelled as Go does
func hostSpellings() (osSpell, archSpell []string) {
	osSpell, ok := osNames[runtime.GOOS]
	if !ok {
		osSpell = []string{runtime.GOOS}
	}
	archSpell, ok = archNames[runtime.GOARCH]
	if !ok {
		archSpell = []string{runtime.GOARCH}
	}
	return osSpell, archSpell
}

// Shown is what tmpl names, for output: the one of have it names at version, else tmpl filled in with the host's usual
// spelling.
func Shown(tmpl, version string, have []string) string {
	if !HasPlaceholder(tmpl) {
		return tmpl
	}
	for _, h := range have {
		if MatchTemplate(tmpl, version, h) {
			return h
		}
	}
	// the assets of a release reached by a pointer are named by another tag's version
	for _, pattern := range expansions(tmpl, "*") {
		for _, h := range have {
			if ok, _ := path.Match(pattern, strings.ToLower(h)); ok {
				return h
			}
		}
	}
	osSpell, archSpell := hostSpellings()
	return strings.NewReplacer(versionToken, version, osToken, osSpell[0], archToken, archSpell[0]).Replace(tmpl)
}
