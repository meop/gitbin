//go:build windows

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"

	"github.com/meop/gitbin/internal/store"
)

const fontRegKey = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Fonts`

func regFontName(fontFile string) string {
	return strings.TrimSuffix(fontFile, filepath.Ext(fontFile)) + " (TrueType)"
}

// The registry is the real user's whatever home gitbin was pointed at, so under a test home it is stood in for by a
// directory there, and a test with no test home can neither register nor unregister a font.
func fontRegistry() (standIn string, real bool) {
	home, err := store.UserHomeDir()
	if err != nil {
		return "", false
	}
	if store.UsingTestHome() {
		return filepath.Join(home, ".font-registry"), false
	}
	return "", true
}

func registerFont(fontFile, fontPath string) error {
	standIn, real := fontRegistry()
	if !real {
		if standIn == "" {
			return errors.New("refusing to register a font in the real registry during tests")
		}
		if err := os.MkdirAll(standIn, 0755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(standIn, regFontName(fontFile)), []byte(fontPath), 0644)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, fontRegKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer func() { _ = k.Close() }()
	return k.SetStringValue(regFontName(fontFile), fontPath)
}

func unregisterFont(fontFile string) {
	standIn, real := fontRegistry()
	if !real {
		if standIn != "" {
			_ = os.Remove(filepath.Join(standIn, regFontName(fontFile)))
		}
		return
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, fontRegKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer func() { _ = k.Close() }()
	_ = k.DeleteValue(regFontName(fontFile))
}

func fontRegistered(fontFile string) bool {
	standIn, real := fontRegistry()
	if !real {
		if standIn == "" {
			return false
		}
		_, err := os.Stat(filepath.Join(standIn, regFontName(fontFile)))
		return err == nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, fontRegKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer func() { _ = k.Close() }()
	_, _, err = k.GetStringValue(regFontName(fontFile))
	return err == nil
}
