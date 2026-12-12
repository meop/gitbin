package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/token"
)

const defaultHost = "github.com"

func newAuthCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Keep a token for a host, see which gitbin uses, or remove one",
		Long: "A token is optional: public releases install without one, and a token lifts the host's rate limits.\n" +
			"gitbin keeps one owner-only file per host in ~/.gitbin/token/<host>, and never reads gh's or glab's own.\n" +
			"An environment variable comes first for the hosts it names: GH_TOKEN then GITHUB_TOKEN for github.com,\n" +
			"GITLAB_TOKEN for gitlab.com, and GH_ENTERPRISE_TOKEN then GITHUB_ENTERPRISE_TOKEN for the one GitHub\n" +
			"Enterprise host GH_HOST names; any other host has its file only.\n" +
			"A token goes to the host it is for, and no other. The host defaults to github.com.",
		Args: cobra.NoArgs,
	}
	login := &cobra.Command{
		Use:   "login [host]",
		Short: "Keep a token for a host, asked for at the terminal or read from stdin",
		Args:  cobra.MaximumNArgs(1),
		RunE:  runAuthLogin,
	}
	login.Flags().Bool("with-token", false, "Read the token from stdin")
	cmd.AddCommand(
		login,
		&cobra.Command{
			Use:   "status [host]",
			Short: "Say which token gitbin uses for a host, or each host with one, and whose it is",
			Args:  cobra.MaximumNArgs(1),
			RunE:  runAuthStatus,
		},
		&cobra.Command{
			Use:   "logout [host]",
			Short: "Remove the token `gitbin auth login` kept for a host",
			Args:  cobra.MaximumNArgs(1),
			RunE:  runAuthLogout,
		},
	)
	return cmd
}

var authInput io.Reader = os.Stdin

func authHost(args []string) (string, error) {
	host := defaultHost
	if len(args) > 0 {
		host = args[0]
	}
	if err := provider.ValidHost(host); err != nil {
		return "", err
	}
	if err := token.ValidHost(host); err != nil {
		return "", err
	}
	return host, nil
}

func authInit(cmd *cobra.Command) (*cmdInit, error) {
	ctx := context.Background()
	if cmd != nil && cmd.Context() != nil {
		ctx = cmd.Context()
	}
	return initCommand(ctx, cmdOptions{Manifest: true, GH: true, Registry: true})
}

func runAuthLogin(cmd *cobra.Command, args []string) error {
	host, err := authHost(args)
	if err != nil {
		ui.Fail("%v", err)
		return errSilent
	}
	ci, err := authInit(cmd)
	if err != nil {
		return err
	}
	withToken, _ := cmd.Flags().GetBool("with-token")
	var tok string
	if withToken || !ui.Interactive() {
		tok, err = bufio.NewReader(authInput).ReadString('\n')
		if err == io.EOF {
			err = nil
		}
	} else {
		tok, err = ui.ReadSecret(fmt.Sprintf("token for %s (paste it, then press enter): ", host))
	}
	if err != nil {
		ui.Fail("reading the token: %v", err)
		return errSilent
	}
	tok = strings.TrimSpace(tok)
	if tok == "" {
		ui.Fail("no token given")
		return errSilent
	}
	prov, login, err := ci.router.Login(cmd.Context(), host, tok)
	if err != nil {
		ui.Fail("%s did not take the token: %v", host, err)
		return errSilent
	}
	path, err := token.Save(host, tok)
	if err != nil {
		ui.Fail("keeping the token: %v", err)
		return errSilent
	}
	ui.Pass("logged in to %s (%s) as %s, the token kept in %s", host, prov, login, path)
	if _, src := token.Lookup(host, prov); src.FromEnv() {
		ui.Warn("%s is set, and gitbin uses it before this token", src)
	}
	return nil
}

// authHosts are the hosts with a token file, and those an environment variable gives a token.
func (ci *cmdInit) authHosts() ([]string, error) {
	hosts, err := token.Hosts()
	if err != nil {
		return nil, err
	}
	for _, h := range []string{"github.com", "gitlab.com", os.Getenv("GH_HOST")} {
		if token.ValidHost(h) != nil || slices.Contains(hosts, h) {
			continue
		}
		if tok, _ := token.Lookup(h, ci.providerOf(h)); tok != "" {
			hosts = append(hosts, h)
		}
	}
	slices.Sort(hosts)
	return hosts, nil
}

func (ci *cmdInit) providerOf(host string) string {
	p, _ := ci.hosts.Known(host)
	return p
}

func runAuthStatus(cmd *cobra.Command, args []string) error {
	ci, err := authInit(cmd)
	if err != nil {
		return err
	}
	var hosts []string
	if len(args) > 0 {
		host, err := authHost(args)
		if err != nil {
			ui.Fail("%v", err)
			return errSilent
		}
		hosts = []string{host}
	} else if hosts, err = ci.authHosts(); err != nil {
		ui.Fail("%v", err)
		return errSilent
	}
	failed := false
	for _, host := range hosts {
		tok, src := token.Lookup(host, ci.providerOf(host))
		if tok == "" {
			ui.Out("%s: no token, so requests are anonymous (`gitbin auth login %s` to keep one)", host, host)
			continue
		}
		prov, login, err := ci.router.Login(cmd.Context(), host, tok)
		if err != nil {
			ui.Fail("%s: the token from %s: %v", host, src, err)
			failed = true
			continue
		}
		ui.Pass("%s (%s): logged in as %s, with the token from %s", host, prov, login, src)
	}
	if len(hosts) == 0 {
		ui.Out("no token for any host, so requests are anonymous (`gitbin auth login [host]` to keep one)")
	}
	if failed {
		return errSilent
	}
	return nil
}

func runAuthLogout(cmd *cobra.Command, args []string) error {
	host, err := authHost(args)
	if err != nil {
		ui.Fail("%v", err)
		return errSilent
	}
	ci, err := authInit(cmd)
	if err != nil {
		return err
	}
	removed, err := token.Remove(host)
	if err != nil {
		ui.Fail("%v", err)
		return errSilent
	}
	if removed {
		ui.Pass("logged out of %s: the token is removed", host)
	} else {
		ui.Out("no token kept for %s, so nothing to remove", host)
	}
	if _, src := token.Lookup(host, ci.providerOf(host)); src.FromEnv() {
		ui.Warn("%s is still set, and gitbin uses it", src)
	}
	return nil
}
