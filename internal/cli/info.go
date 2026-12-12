package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
)

func newInfoCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "info <name> [name...]",
		Aliases: []string{"i", "show"},
		Short:   "Show the release and available assets of packages",
		Args:    cobra.MinimumNArgs(1),
		RunE:    runInfo,
	}
}

type infoJob struct {
	idx    int
	ver    string
	source string
	pick   pickedSource
}

type infoFetch struct {
	rel provider.Release
	// tag is the registry's tag template, "" for the default
	tag string
}

type infoOutcome struct {
	arg      string
	pkgName  string
	source   string
	localErr error
	fetch    infoFetch
	fetchErr error
}

func runInfo(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ci, err := initCommand(ctx, cmdOptions{Manifest: true, GH: true, Registry: true})
	if err != nil {
		return err
	}
	cfg := ci.cfg
	client := ci.client

	// Phase 1 records errors rather than printing them, so output keeps argument order after the parallel fetch.
	outcomes := make([]infoOutcome, len(args))
	var jobs []infoJob
	for i, arg := range args {
		pkgName, ver, _ := config.ParseVersionSuffix(arg)
		outcomes[i] = infoOutcome{arg: arg, pkgName: pkgName}
		pick, err := chooseSource(ctx, ci, pkgName, ver)
		if err != nil {
			outcomes[i].localErr = err
			continue
		}
		outcomes[i].pkgName = pick.name
		outcomes[i].source = pick.source
		jobs = append(jobs, infoJob{idx: i, ver: ver, source: pick.source, pick: pick})
	}

	tasks := make([]parallel.Task[infoFetch], len(jobs))
	for i, job := range jobs {
		tasks[i] = parallel.Task[infoFetch]{
			Name: outcomes[job.idx].pkgName,
			Run: func() (infoFetch, error) {
				rel, err := releaseOf(ctx, client, job.pick, job.ver)
				if err != nil {
					return infoFetch{}, err
				}
				return infoFetch{rel: rel, tag: string(job.pick.spec.Tag)}, nil
			},
		}
	}
	for i, res := range parallel.Run(ctx, tasks, cfg.NumParallel) {
		idx := jobs[i].idx
		outcomes[idx].fetch = res.Value
		outcomes[idx].fetchErr = res.Err
	}

	var hadErrors bool
	for _, o := range outcomes {
		ui.Break()
		ui.Out("info: %s", o.pkgName)
		if o.localErr != nil {
			ui.Fail("%s: %v", o.arg, o.localErr)
			hadErrors = true
			continue
		}

		ui.Break()
		ui.Out("%s (%s)", o.arg, o.source)
		if descr := ci.registry.EntryFor(o.pkgName, o.source).Descr; descr != "" {
			ui.Out("%s", descr)
		}
		ui.Out("%s", strings.Repeat("─", 60))

		if o.fetchErr != nil {
			ui.Fail("%v", o.fetchErr)
			hadErrors = true
			continue
		}

		printReleaseInfo(o.fetch.rel, o.fetch.tag)
	}
	if hadErrors {
		return errSilent
	}
	return nil
}

func printReleaseInfo(rel provider.Release, tagTemplate string) {
	ui.Out("  tag: %s", config.NormalizeVersion(rel.TagName))
	if tagTemplate != "" {
		ui.Out("  tag template: %s", tagTemplate)
	}
	ui.Out("  assets:")
	for _, a := range rel.Assets {
		ui.Out("    %-60s %d bytes", a.Name, a.Size)
	}
}
