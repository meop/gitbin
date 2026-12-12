package main

import (
	"os"

	"github.com/meop/gitbin/internal/cli"
	"github.com/meop/golie/ui"
)

var version = "dev"

func main() {
	cli.SetVersion(version)
	root := cli.NewRootCmd()
	cmd, err := root.ExecuteC()
	if err != nil {
		if err.Error() != "" {
			// errSilent means a subcommand already reported its failure; anything else is a cobra error nothing has shown yet.
			ui.Fail("%v", err)
			_ = cmd.Help()
		}
		os.Exit(1)
	}
}
