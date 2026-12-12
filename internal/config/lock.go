package config

import (
	"path/filepath"

	"github.com/meop/golie/lock"

	"github.com/meop/gitbin/internal/store"
)

var lockPathFn = defaultLockPath

func defaultLockPath() (string, error) {
	dir, err := store.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".lock"), nil
}

// CheckLock tries the lock once, without blocking, and returns nil if it is free.
func CheckLock() error {
	path, err := lockPathFn()
	if err != nil {
		return err
	}
	return lock.Check(path, "gitbin")
}

func AcquireLock() (func(), error) {
	path, err := lockPathFn()
	if err != nil {
		return nil, err
	}
	return lock.Acquire(path, "gitbin")
}
