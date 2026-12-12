package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/meop/golie/manifest"
)

// ParseVersionSuffix splits "fzf@0.70" into ("fzf", "0.70", true), and a name without "@" into (name, "", false).
func ParseVersionSuffix(arg string) (name, version string, pinned bool) {
	return manifest.ParseKey(arg)
}

// ValidateName returns an error if name is not a simple filename.
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("package name cannot be empty")
	}
	if strings.ContainsAny(name, "/\\ ") {
		return fmt.Errorf("name must be a simple filename with no slashes or spaces (got %q)\n  hint: use a plain name like 'gh', 'fzf', 'ripgrep'", name)
	}
	return nil
}

var builtinSources = map[string]string{
	"gh": RepoGh.Source,
}

// CanonicalName is the manifest's or the registry's key for what was typed, a key or an alias taken whole, case aside.
// A name that is nobody's comes back unchanged. Keys win over aliases, and the registry is walked sorted, so a
// contested alias resolves the same way every run.
func CanonicalName(name string, manifest *Manifest, reg Registry) string {
	if manifest != nil {
		if _, ok := manifest.Sources[name]; ok {
			return name
		}
	}
	if _, ok := builtinSources[name]; ok {
		return name
	}
	if _, ok := reg.Pkgs[name]; ok {
		return name
	}
	keys := reg.Names()
	if manifest != nil {
		for k := range manifest.Sources {
			if SameName(k, name) {
				return k
			}
		}
	}
	for _, k := range keys {
		if SameName(k, name) {
			return k
		}
	}
	for _, k := range keys {
		for _, e := range reg.Pkgs[k] {
			if slices.ContainsFunc(e.Aliases, func(alias string) bool { return SameName(alias, name) }) {
				return k
			}
		}
	}
	return name
}

// LookupSources are a bare name's sources from what is installed, the built-ins and the registry, never a host
// lookup. What is installed or built in is one source; the registry has one per distinct source.
func LookupSources(name string, manifest *Manifest, reg Registry) []string {
	if manifest != nil {
		if src, ok := manifest.Sources[name]; ok {
			return []string{src}
		}
	}
	if src, ok := builtinSources[name]; ok {
		return []string{src}
	}
	var sources []string
	for _, e := range reg.Pkgs[name] {
		sources = append(sources, e.Source)
	}
	return sources
}
