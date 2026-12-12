package config

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/meop/gitbin/internal/ghapi"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/store"
)

// RegistryEntry is one registry entry. Its key is the name gitbin installs it under; an alias is another way to say
// that name, never a second name to install it as.
type RegistryEntry struct {
	Source  string
	Descr   string
	Aliases []string
	Spec
}

// HostConflict is a host that two registry files give different providers.
type HostConflict struct {
	Host      string
	Providers map[string][]string
}

func (c HostConflict) Error() string {
	names := make([]string, 0, len(c.Providers))
	for p := range c.Providers {
		names = append(names, p)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, p := range names {
		parts[i] = fmt.Sprintf("%s in %s", p, strings.Join(c.Providers[p], ", "))
	}
	return fmt.Sprintf("registry files disagree on the provider of host %s: %s", c.Host, strings.Join(parts, "; "))
}

// Registry is every registry file merged.
type Registry struct {
	// Pkgs is each name's entries, one per distinct source, in file order.
	Pkgs  map[string][]RegistryEntry
	Hosts map[string]string
	// Conflicts are the hosts the files disagree on; they are not in Hosts.
	Conflicts map[string]HostConflict
}

// Add files an entry under name. An entry with a source the name already has keeps its description and gains the
// later one's aliases.
func (r *Registry) Add(name string, e RegistryEntry) {
	if r.Pkgs == nil {
		r.Pkgs = map[string][]RegistryEntry{}
	}
	entries := r.Pkgs[name]
	for i, have := range entries {
		if have.Source != e.Source {
			continue
		}
		if have.Descr == "" {
			entries[i].Descr = e.Descr
		}
		if have.Tag == "" {
			entries[i].Tag = e.Tag
		}
		if have.Pointer == "" {
			entries[i].Pointer = e.Pointer
		}
		for _, a := range e.Aliases {
			if !slices.Contains(have.Aliases, a) {
				entries[i].Aliases = append(entries[i].Aliases, a)
			}
		}
		return
	}
	r.Pkgs[name] = append(entries, e)
}

// Names are the package names, sorted.
func (r Registry) Names() []string {
	names := make([]string, 0, len(r.Pkgs))
	for k := range r.Pkgs {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// Entry is the first entry for name, or the zero entry.
func (r Registry) Entry(name string) RegistryEntry {
	if es := r.Pkgs[name]; len(es) > 0 {
		return es[0]
	}
	return RegistryEntry{}
}

// AliasesOf are the aliases of every entry of name.
func (r Registry) AliasesOf(name string) []string {
	var aliases []string
	for _, e := range r.Pkgs[name] {
		aliases = append(aliases, e.Aliases...)
	}
	return aliases
}

// EntryFor is name's entry that has source, or else its first.
func (r Registry) EntryFor(name, source string) RegistryEntry {
	for _, e := range r.Pkgs[name] {
		if e.Source == source {
			return e
		}
	}
	return r.Entry(name)
}

// SpecFor is the Spec of name's entry for source, else of any entry for source, else the zero Spec.
func (r Registry) SpecFor(name, source string) Spec {
	for _, e := range r.Pkgs[name] {
		if e.Source == source {
			return e.Spec
		}
	}
	for _, n := range r.Names() {
		for _, e := range r.Pkgs[n] {
			if e.Source == source {
				return e.Spec
			}
		}
	}
	return Spec{}
}

var registryProviders = []string{"github", "gitlab"}

type registryTOML struct {
	Pkg  map[string]pkgTOML  `toml:"pkg"`
	Host map[string]hostTOML `toml:"host"`
}

type pkgTOML struct {
	Source  string   `toml:"source"`
	Descr   string   `toml:"descr"`
	Aliases []string `toml:"aliases"`
	Tag     string   `toml:"tag"`
	Pointer string   `toml:"pointer"`
}

type hostTOML struct {
	Provider string `toml:"provider"`
}

type registryFile struct {
	pkgs  map[string]RegistryEntry
	hosts map[string]string
}

// parseRegistryFile decodes one registry file:
//
//	[pkg.rg]
//	source = "github.com/BurntSushi/ripgrep"
//	descr = "Line-oriented regex search tool."
//	aliases = ["ripgrep"]
//
//	[pkg.bun]
//	source = "github.com/oven-sh/bun"
//	tag = "bun-v{version}"
//
//	[host."git.example.org"]
//	provider = "gitlab"
//
// `tag` holds {version} exactly once ("v{version}" when absent); `pointer` names an asset whose content is the tag
// holding the binaries. Anything unknown or invalid is an error: the registry and gitbin change together.
func parseRegistryFile(data []byte, path string) (registryFile, error) {
	var generic map[string]any
	if _, err := toml.Decode(string(data), &generic); err != nil {
		return registryFile{}, fmt.Errorf("malformed %s: %w", path, err)
	}
	for _, table := range []string{"pkg", "host"} {
		v, ok := generic[table]
		if !ok {
			continue
		}
		entries, isTable := v.(map[string]any)
		if !isTable {
			return registryFile{}, fmt.Errorf("malformed %s: %s is not a table", path, table)
		}
		for name, e := range entries {
			if _, isTable := e.(map[string]any); !isTable {
				return registryFile{}, fmt.Errorf("malformed %s: %s.%s is not a table", path, table, name)
			}
		}
	}
	var raw registryTOML
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return registryFile{}, fmt.Errorf("malformed %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		return registryFile{}, fmt.Errorf("malformed %s: unknown key %s", path, undecoded[0])
	}
	f := registryFile{pkgs: make(map[string]RegistryEntry, len(raw.Pkg)), hosts: make(map[string]string, len(raw.Host))}
	for name, e := range raw.Pkg {
		if name == "" {
			return registryFile{}, fmt.Errorf("malformed %s: a pkg has no name", path)
		}
		if e.Source == "" {
			return registryFile{}, fmt.Errorf("malformed %s: pkg.%s has no source", path, name)
		}
		entry := RegistryEntry{Source: e.Source, Descr: e.Descr, Aliases: slices.DeleteFunc(e.Aliases, func(a string) bool { return a == "" })}
		if e.Tag != "" {
			tag, err := ParseTagTemplate(e.Tag)
			if err != nil {
				return registryFile{}, fmt.Errorf("malformed %s: pkg.%s: %w", path, name, err)
			}
			entry.Tag = tag
		}
		if strings.ContainsAny(e.Pointer, "/\\") || e.Pointer == "." || e.Pointer == ".." {
			return registryFile{}, fmt.Errorf("malformed %s: pkg.%s: pointer %q is not a file name", path, name, e.Pointer)
		}
		entry.Pointer = e.Pointer
		f.pkgs[name] = entry
	}
	for host, h := range raw.Host {
		if host == "" {
			return registryFile{}, fmt.Errorf("malformed %s: a host has no name", path)
		}
		if !slices.Contains(registryProviders, h.Provider) {
			return registryFile{}, fmt.Errorf("malformed %s: host.%s has provider %q, want one of %s", path, host, h.Provider, strings.Join(registryProviders, ", "))
		}
		f.hosts[host] = h.Provider
	}
	return f, nil
}

// A directory that does not exist has none.
func registryFiles(dir string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".toml") {
			paths = append(paths, path)
		}
		return nil
	})
	sort.Strings(paths)
	return paths, err
}

// LoadRegistry reads and merges every .toml file below ~/.gitbin/registry, in path order. A missing directory is an
// empty registry.
func LoadRegistry() (Registry, error) {
	base, err := store.RegistryBaseDir()
	if err != nil {
		return Registry{}, err
	}
	paths, err := registryFiles(base)
	if err != nil {
		return Registry{}, err
	}
	var reg Registry
	statedBy := map[string]map[string][]string{} // host → provider → files
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return Registry{}, err
		}
		f, err := parseRegistryFile(data, path)
		if err != nil {
			return Registry{}, err
		}
		rel, relErr := filepath.Rel(base, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		for name, e := range f.pkgs {
			reg.Add(name, e)
		}
		for host, p := range f.hosts {
			if statedBy[host] == nil {
				statedBy[host] = map[string][]string{}
			}
			statedBy[host][p] = append(statedBy[host][p], rel)
		}
	}
	for host, providers := range statedBy {
		if len(providers) > 1 {
			if reg.Conflicts == nil {
				reg.Conflicts = map[string]HostConflict{}
			}
			reg.Conflicts[host] = HostConflict{Host: host, Providers: providers}
			continue
		}
		if reg.Hosts == nil {
			reg.Hosts = map[string]string{}
		}
		for p := range providers {
			reg.Hosts[host] = p
		}
	}
	return reg, nil
}

// SyncResult is the short digests of a registry source's files before and after a refresh; From is "" when it had none.
type SyncResult struct {
	Source   string
	From, To string
	Err      error
}

// RefreshRegistry pulls the registry files of each configured source. fetching, when not nil, is told each file just
// before it is downloaded.
func RefreshRegistry(fetching func(source, path string)) ([]SyncResult, error) {
	cfg, err := LoadSettings()
	if err != nil {
		return nil, err
	}
	sources := cfg.Sources()

	tasks := make([]parallel.Task[SyncResult], len(sources))
	for i, source := range sources {
		tasks[i] = parallel.Task[SyncResult]{
			Name: source,
			Run: func() (SyncResult, error) {
				from, to, err := fetchAndCacheRegistry(source, fetching)
				return SyncResult{Source: source, From: from, To: to, Err: err}, nil
			},
		}
	}

	parResults := parallel.Run(context.Background(), tasks, cfg.NumParallel)
	results := make([]SyncResult, len(parResults))
	var fetchErrs []string
	for i, res := range parResults {
		results[i] = res.Value
		if res.Value.Err != nil {
			fetchErrs = append(fetchErrs, fmt.Sprintf("%s: %v", res.Value.Source, res.Value.Err))
		}
	}
	if len(fetchErrs) > 0 {
		return results, fmt.Errorf("%s", strings.Join(fetchErrs, "; "))
	}
	return results, nil
}

// RegistryLabel is how a registry source is named in output.
func RegistryLabel(source string) string { return "registry - " + source }

// RegistryVersion is the short digest of source's registry files here, "" when there are none, and their directory.
func RegistryVersion(source string) (version, dir string, err error) {
	dir, err = store.RegistryDir(source)
	if err != nil {
		return "", "", err
	}
	have, err := cachedRegistryFiles(dir)
	if err != nil {
		return "", dir, err
	}
	return digestOf(have), dir, nil
}

func cachedRegistryFiles(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	have := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		have[e.Name()] = gitBlobHash(data)
	}
	return have, nil
}

func digestOf(files map[string]string) string {
	if len(files) == 0 {
		return ""
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha1.New()
	for _, n := range names {
		_, _ = fmt.Fprintf(h, "%s\x00%s\n", n, files[n])
	}
	return short(hex.EncodeToString(h.Sum(nil)))
}

// fetchAndCacheRegistry fetches only the files whose git hash differs from the copy here, and deletes those gone
// upstream. Nothing is written when any file fails to download or is invalid.
func fetchAndCacheRegistry(source string, fetching func(source, path string)) (from, to string, err error) {
	slug := strings.TrimPrefix(source, "github.com/")
	if !strings.Contains(slug, "/") {
		return "", "", fmt.Errorf("invalid registry source %q (want github.com/owner/repo)", source)
	}
	dir, err := store.RegistryDir(source)
	if err != nil {
		return "", "", err
	}
	have, err := cachedRegistryFiles(dir)
	if err != nil {
		return "", "", err
	}
	from = digestOf(have)
	ctx := context.Background()
	var listed []struct {
		Path string `json:"path"`
		SHA  string `json:"sha"`
		Type string `json:"type"`
	}
	if err := ghapi.GetJSON(ctx, fmt.Sprintf("repos/%s/contents", slug), &listed); err != nil {
		return from, from, err
	}
	latest := map[string]string{}
	for _, e := range listed {
		if !strings.Contains(e.Path, "/") && strings.HasSuffix(e.Path, ".toml") && (e.Type == "" || e.Type == "file") {
			latest[e.Path] = e.SHA
		}
	}
	if len(latest) == 0 {
		return from, from, fmt.Errorf("no .toml files at the root of %s", source)
	}
	names := make([]string, 0, len(latest))
	for n := range latest {
		names = append(names, n)
	}
	sort.Strings(names)
	fetched := map[string][]byte{}
	for _, name := range names {
		if latest[name] == have[name] {
			continue
		}
		if fetching != nil {
			fetching(source, name)
		}
		data, err := ghapi.GetRaw(ctx, fmt.Sprintf("repos/%s/contents/%s", slug, name), "application/vnd.github.raw+json")
		if err != nil {
			return from, from, err
		}
		if _, err := parseRegistryFile(data, name+" from "+source); err != nil {
			return from, from, err
		}
		fetched[name] = data
	}
	for name, data := range fetched {
		path := filepath.Join(dir, name)
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0644); err != nil {
			return from, from, err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return from, from, err
		}
	}
	for name := range have {
		if _, ok := latest[name]; !ok {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				return from, from, err
			}
		}
	}
	return from, digestOf(latest), nil
}

// gitBlobHash is the hash git, and so GitHub, gives a file with this content.
func gitBlobHash(data []byte) string {
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func short(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}
