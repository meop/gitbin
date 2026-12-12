package cli

import (
	"context"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/resolve"
)

func newFindCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "find [term...]",
		Aliases: []string{"f", "fi", "se", "search"},
		Short:   "List registry packages by name, alias, source or description; look an org/project up on the hosts",
		RunE:    runFind,
	}
	addNameFormatFlags(cmd)
	return cmd
}

type registryMatch struct {
	name    string
	aliases []string
	source  string
	descr   string
}

func newRegistryMatch(name string, entry config.RegistryEntry) registryMatch {
	return registryMatch{name: name, aliases: entry.Aliases, source: entry.Source, descr: entry.Descr}
}

// registryFound is the widest match gitbin makes: the term starts a word of the name, an alias, owner/repo or the
// description. Commands that act take a name or alias whole.
func registryFound(name string, entry config.RegistryEntry, term string) bool {
	if config.WordStartsWith(name, term) ||
		config.WordStartsWith(strings.TrimPrefix(entry.Source, "github.com/"), term) ||
		config.WordStartsWith(entry.Descr, term) {
		return true
	}
	return slices.ContainsFunc(entry.Aliases, func(alias string) bool {
		return config.WordStartsWith(alias, term)
	})
}

func runFind(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	if cmd != nil && cmd.Context() != nil {
		ctx = cmd.Context()
	}
	onHosts := slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "/") })
	ci, err := initCommand(ctx, cmdOptions{Manifest: true, Registry: true, GH: onHosts})
	if err != nil {
		return err
	}
	registry := ci.registry
	if len(registry.Pkgs) == 0 && !onHosts {
		ui.Out("no registry packages cached")
		return nil
	}

	if len(args) == 0 {
		var all []registryMatch
		for _, name := range registry.Names() {
			for _, entry := range registry.Pkgs[name] {
				all = append(all, newRegistryMatch(name, entry))
			}
		}
		names := matchNames(all)
		if ui.NamesOnly() {
			ui.Names(names)
			return nil
		}
		printMatchTable(all)
		return nil
	}

	for _, term := range args {
		ui.Break()
		if len(args) > 1 {
			ui.Out("find: %s", term)
		}

		if strings.Contains(term, "/") {
			findPath(ctx, ci, term)
			continue
		}

		var matches []registryMatch
		for _, name := range registry.Names() {
			for _, entry := range registry.Pkgs[name] {
				if registryFound(name, entry, term) {
					matches = append(matches, newRegistryMatch(name, entry))
				}
			}
		}

		if len(matches) == 0 {
			ui.Out("no registry packages matching %q, name it as org/project to look on the hosts", term)
			continue
		}

		names := matchNames(matches)
		if ui.NamesOnly() {
			ui.Names(names)
			continue
		}
		printMatchTable(matches)
	}
	return nil
}

// findPath lists rather than acts: the registry's matches when it has any, else every known host's result, with nothing
// picked.
func findPath(ctx context.Context, ci *cmdInit, term string) {
	out, err := ci.resolver.Find(ctx, term)
	if err != nil {
		ui.Fail("%s: %v", term, err)
		return
	}
	if len(out.Results) == 0 {
		var matches []registryMatch
		for _, m := range out.Matches {
			matches = append(matches, newRegistryMatch(m.Name, ci.registry.EntryFor(m.Name, m.Source)))
		}
		if len(matches) == 0 {
			ui.Out("%s", noMatch(term, out))
			return
		}
		names := matchNames(matches)
		if ui.NamesOnly() {
			ui.Names(names)
		} else {
			printMatchTable(matches)
		}
		return
	}
	var names []string
	rows := make([][]string, len(out.Results))
	for i, r := range out.Results {
		result := r.Status.String()
		switch r.Status {
		case resolve.Found:
			result += " " + config.NormalizeVersion(r.Release.TagName)
			names = append(names, r.Source)
		case resolve.Failed:
			result += ": " + r.Err.Error()
		}
		rows[i] = []string{r.Host, r.Source, result}
	}
	if ui.NamesOnly() {
		ui.Names(names)
		return
	}
	if out.Note != "" {
		ui.Out("%s", out.Note)
	}
	ui.Table([]string{"host", "source", "result"}, rows, nil)
}

// printMatchTable drops the aliases and descr columns when no match has one.
func printMatchTable(matches []registryMatch) {
	withAliases := slices.ContainsFunc(matches, func(m registryMatch) bool { return len(m.aliases) > 0 })
	withDescr := slices.ContainsFunc(matches, func(m registryMatch) bool { return m.descr != "" })
	headers := []string{"name"}
	if withAliases {
		headers = append(headers, "aliases")
	}
	headers = append(headers, "source")
	if withDescr {
		headers = append(headers, "descr")
	}
	rows := make([][]string, len(matches))
	for i, m := range matches {
		rows[i] = []string{m.name}
		if withAliases {
			rows[i] = append(rows[i], strings.Join(m.aliases, ", "))
		}
		rows[i] = append(rows[i], m.source)
		if withDescr {
			rows[i] = append(rows[i], m.descr)
		}
	}
	ui.Table(headers, rows, nil)
}

func matchNames(matches []registryMatch) []string {
	names := make([]string, len(matches))
	for i, m := range matches {
		names[i] = m.name
	}
	return slices.Compact(names)
}
