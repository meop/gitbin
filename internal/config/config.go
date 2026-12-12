package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"github.com/meop/gitbin/internal/store"
)

type Settings struct {
	CacheTTL        string            `toml:"cache_ttl"`
	Color           map[string]string `toml:"color"`
	NoColor         bool              `toml:"no_color"`
	NumParallel     int               `toml:"num_parallel"`
	RegistrySources []string          `toml:"registry_sources"`
	SkipHashCheck   bool              `toml:"skip_hash_check"`
}

// Sources are the configured registry sources, or the default's when none are.
func (s *Settings) Sources() []string {
	if len(s.RegistrySources) == 0 {
		return defaultSettings().RegistrySources
	}
	return s.RegistrySources
}

func defaultSettings() *Settings {
	return &Settings{
		CacheTTL: "5m",
		Color: map[string]string{
			"fail": "red",
			"info": "blue",
			"new":  "cyan",
			"old":  "magenta",
			"pass": "green",
			"warn": "yellow",
		},
		NoColor:         false,
		NumParallel:     5,
		RegistrySources: []string{RepoGitbinConfig.Source},
		SkipHashCheck:   false,
	}
}

func LoadSettings() (*Settings, error) {
	path, err := store.ConfigPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return defaultSettings(), nil
	}
	if err != nil {
		return nil, err
	}
	s := defaultSettings()
	md, err := toml.Decode(string(data), s)
	if err != nil {
		return nil, err
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		warnUndecoded(path, undecoded)
	}
	return s, nil
}

var warnOut io.Writer = os.Stderr

var (
	warnedMu sync.Mutex
	warned   = map[string]bool{}
)

// warnUndecoded warns once per run of keys gitbin does not know, so a stale one is not silently ignored.
func warnUndecoded(path string, keys []toml.Key) {
	warnedMu.Lock()
	defer warnedMu.Unlock()
	if warned[path] {
		return
	}
	warned[path] = true
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = k.String()
	}
	_, _ = fmt.Fprintf(warnOut, "warning: %s has keys gitbin does not know, which are ignored: %s\n", path, strings.Join(names, ", "))
}

func EnsureDirs() error {
	base, err := store.Dir()
	if err != nil {
		return err
	}
	for _, dir := range []string{
		filepath.Join(base, "bin"),
		filepath.Join(base, "extract"),
		filepath.Join(base, "download"),
		filepath.Join(base, "registry"),
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	return nil
}
