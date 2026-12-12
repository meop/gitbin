// Package shim stamps and removes the shims in ~/.gitbin/bin.
package shim

import (
	"path/filepath"

	golie "github.com/meop/golie/shim"

	"github.com/meop/gitbin/internal/store"
)

// Stamper is gitbin's: shims in bin, mallet under vendor. Only a shim pointing into the extract dir is gitbin's.
func Stamper() (golie.Stamper, error) {
	binDir, err := store.BinDir()
	if err != nil {
		return golie.Stamper{}, err
	}
	shimDir, err := store.ShimDir()
	if err != nil {
		return golie.Stamper{}, err
	}
	extracts, err := store.ExtractsDir()
	if err != nil {
		return golie.Stamper{}, err
	}
	return golie.Stamper{Tool: "gitbin", BinDir: binDir, MalletDir: shimDir, Owned: extracts}, nil
}

// IsShim reports whether path is a shim gitbin stamped. It guards every write and delete: the bin directory may hold
// binaries gitbin knows nothing about.
func IsShim(path string) bool {
	s, err := Stamper()
	return err == nil && s.IsShim(path)
}

// Create stamps a shim at ~/.gitbin/bin/shimName that execs the binary inside pkgDir/binSubdir.
func Create(shimName, binaryName, pkgDir, binSubdir string, force bool) error {
	s, err := Stamper()
	if err != nil {
		return err
	}
	return s.Create(shimName, filepath.Join(pkgDir, binSubdir, binaryName), force)
}

// Remove deletes the shim for shimName. A file of that name gitbin did not stamp is left alone.
func Remove(shimName string) error {
	s, err := Stamper()
	if err != nil {
		return err
	}
	return s.Remove(shimName)
}
