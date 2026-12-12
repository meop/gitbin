package cli

import (
	"context"

	"github.com/meop/golie/ui"
	"github.com/meop/golie/vendored"
	"github.com/meop/golie/wedge"

	"github.com/meop/gitbin/internal/store"
)

// syncWedge fetches wedge's latest only when nothing is vendored; otherwise it uses what is there, with no network.
func syncWedge(ctx context.Context) error {
	shimDir, r, err := wedgeRelease()
	if err != nil {
		return err
	}
	// The vendored toolchain isn't the change being previewed, and fetching it would write to disk.
	if dryRun && r.Installed(shimDir) == "" {
		return nil
	}
	_, err = r.Ensure(ctx, shimDir, vendored.Options{Fetching: fetchingVendored("wedge")})
	return err
}

func refreshWedge(ctx context.Context) (from, to string, err error) {
	shimDir, r, err := wedgeRelease()
	if err != nil {
		return "", "", err
	}
	return r.Refresh(ctx, shimDir, vendored.Options{Fetching: fetchingVendored("wedge")})
}

func wedgeRelease() (string, vendored.Release, error) {
	shimDir, err := store.ShimDir()
	if err != nil {
		return "", vendored.Release{}, err
	}
	r, err := wedge.Here()
	return shimDir, r, err
}

func fetching(label string) func(path string) {
	return func(path string) { ui.Out("%s: asset fetching [%s]...", label, path) }
}

func fetchingVendored(name string) func(archive string) { return fetching(vendored.Label(name)) }
