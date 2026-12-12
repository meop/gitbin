package cli

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"
	"github.com/meop/golie/vendored"

	"github.com/meop/gitbin/internal/config"
)

func newPullCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "pull",
		Aliases: []string{"p", "pu", "refresh", "ref"},
		Short:   "Pull registry sources, and the wedge gitbin uses, to their latest",
		Args:    cobra.NoArgs,
		RunE:    runPull,
	}
}

func runPull(cmd *cobra.Command, args []string) error {
	ci, err := initCommand(context.Background(), cmdOptions{Lock: true})
	if err != nil {
		return err
	}
	defer ci.close()

	var hadErrors bool
	ctx := context.Background()
	for _, tool := range []struct {
		name    string
		refresh func(context.Context) (string, string, error)
	}{
		{"wedge", refreshWedge},
	} {
		from, to, err := tool.refresh(ctx)
		if err != nil {
			ui.Fail("%s: %v", vendored.Label(tool.name), err)
			hadErrors = true
			continue
		}
		ui.Pass("%s", vendored.Said(vendored.Label(tool.name), from, to))
		if tool.name == "wedge" && from != "" && from != to {
			ui.Out("%s: shims keep the wedge that stamped them until [gitbin renew]", vendored.Label("wedge"))
		}
	}

	syncResults, err := config.RefreshRegistry(func(source, path string) { fetching(config.RegistryLabel(source))(path) })
	if syncResults == nil && err != nil {
		// RefreshRegistry returns (nil, err) only when it cannot load settings; otherwise each source's result carries its own
		// error. Without this the command would exit 0 silently.
		ui.Fail("%v", err)
		return errSilent
	}
	for _, r := range syncResults {
		if r.Err != nil {
			ui.Fail("%s: %v", config.RegistryLabel(r.Source), r.Err)
			hadErrors = true
		} else {
			ui.Pass("%s", vendored.Said(config.RegistryLabel(r.Source), r.From, r.To))
		}
	}
	if hadErrors {
		return errSilent
	}
	return nil
}
