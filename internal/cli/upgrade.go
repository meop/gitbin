package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/golie/sig"
	"github.com/meop/golie/ui"
	"github.com/meop/golie/upgrade"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/store"
)

// Upgrade uses plain page and release downloads, not the API, so it needs no token. SHA256SUMS is checked against the
// release key's signature before the archive is.
var self = upgrade.Self{Name: binGitbin, ReleasesURL: "https://github.com/meop/gitbin/releases/", Key: sig.ReleaseKey}

// A gitbin running from anywhere but ~/.gitbin/bin is upgraded by whatever put it there.
func installedSelf() (upgrade.Self, error) {
	binDir, err := store.BinDir()
	if err != nil {
		return upgrade.Self{}, err
	}
	s := self
	s.Dir = binDir
	return s, nil
}

func newUpgradeCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "upgrade",
		Aliases: []string{"upg"},
		Short:   "Upgrade gitbin to its latest release",
		Args:    cobra.NoArgs,
		RunE:    runUpgrade,
	}
}

// runUpgrade upgrades gitbin and nothing else: its vendored tools are pinned and synced at runtime. The archive is
// checked against the release's SHA256SUMS before the running binary is replaced.
func runUpgrade(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ci, err := initCommand(ctx, cmdOptions{Lock: true})
	if err != nil {
		return err
	}
	defer ci.close()
	cfg := ci.cfg

	failed := func(err error) error {
		ui.Fail("%s: %v", binGitbin, err)
		ui.Failures("component", []ui.Failure{{Name: binGitbin, Reason: err.Error()}}, nil, nil)
		return errSilent
	}

	// checked before any request: a gitbin that will not be replaced has no use for the newest release
	self, err := installedSelf()
	if err != nil {
		return failed(err)
	}
	if err := self.Check(); err != nil {
		if elsewhere, ok := errors.AsType[*upgrade.NotSelfInstalledError](err); ok {
			ui.Fail(msgCannotUpgradeItself, binGitbin, elsewhere.Running)
			return errSilent
		}
		return failed(err)
	}

	tag, err := self.LatestTag(ctx)
	if err != nil {
		return failed(err)
	}
	if strings.TrimPrefix(tag, "v") == strings.TrimPrefix(version, "v") {
		ui.Out(msgGitbinUpToDate)
		return nil
	}
	latest := config.NormalizeVersion(tag)

	if !ui.Gate(
		[]string{"name", "version", "update"},
		[][]string{{binGitbin, version, latest}},
		[]func(string) string{nil, colorfn(cfg, "old"), colorfn(cfg, "new")},
		fmt.Sprintf("upgrade %s to %s", binGitbin, latest),
	) {
		return nil
	}

	fetching := func(asset string) { ui.Out("%s: asset fetching [%s]...", binGitbin, asset) }
	if err := self.Install(ctx, tag, fetching); err != nil {
		return failed(err)
	}
	ui.Pass("upgraded %s to %s", binGitbin, latest)
	return nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0755)
}
