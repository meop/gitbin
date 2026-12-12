package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/fakegitlab"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/gitbin/internal/token"
)

func authCmd(t *testing.T, sub string, args ...string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	ui.SetOutput(&buf)
	ui.SetErrOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout); ui.SetErrOutput(os.Stderr) })
	for _, c := range newAuthCmd().Commands() {
		if c.Name() == sub {
			if err := c.ParseFlags(args); err != nil {
				t.Fatal(err)
			}
			c.SetContext(cmdWithContext().Context())
			return c, &buf
		}
	}
	t.Fatalf("no auth %s", sub)
	return nil, nil
}

func authHome(t *testing.T) {
	t.Helper()
	withHome(t)
	fakeAPI(t)
	t.Setenv("GH_TOKEN", "")
}

func login(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	authInput = strings.NewReader(input)
	t.Cleanup(func() { authInput = os.Stdin })
	cmd, out := authCmd(t, "login", "--with-token")
	err := runAuthLogin(cmd, args)
	return out.String(), err
}

func tokenPath(t *testing.T, host string) string {
	t.Helper()
	path, err := token.File(host)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// login keeps a token GitHub takes, owner-only, and status then says whose it is
func TestAuthLogin_KeepsATokenGitHubTakes(t *testing.T) {
	authHome(t)
	out, err := login(t, fakegh.Token+"\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	path := tokenPath(t, "github.com")
	home, _ := store.UserHomeDir()
	if want := filepath.Join(home, ".gitbin", "token", "github.com"); path != want {
		t.Errorf("token path %q, want %q", path, want)
	}
	data, rerr := os.ReadFile(path)
	if rerr != nil || strings.TrimSpace(string(data)) != fakegh.Token {
		t.Fatalf("token file: %q, %v", data, rerr)
	}
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
		t.Errorf("token file mode %v, want 0600", fi.Mode().Perm())
	}
	if !strings.Contains(out, "github.com") || !strings.Contains(out, "as tester") {
		t.Errorf("login says whose token it is:\n%s", out)
	}

	cmd, buf := authCmd(t, "status")
	if err := runAuthStatus(cmd, nil); err != nil || !strings.Contains(buf.String(), "tester") || !strings.Contains(buf.String(), path) {
		t.Errorf("status: %v\n%s", err, buf)
	}
	if strings.Contains(buf.String(), fakegh.Token) {
		t.Errorf("status printed the token:\n%s", buf)
	}
}

// a token GitHub turns away is not kept
func TestAuthLogin_RefusesATokenGitHubTurnsAway(t *testing.T) {
	authHome(t)
	if _, err := login(t, "wrong\n"); err == nil {
		t.Fatal("a refused token was taken")
	}
	if tok, _ := token.FileToken("github.com"); tok != "" {
		t.Errorf("a refused token was kept: %q", tok)
	}
	if _, err := login(t, "\n"); err == nil {
		t.Error("an empty token was taken")
	}
}

// login to gitlab.com is checked on GitLab's API and kept under its host
func TestAuthLogin_GitLab(t *testing.T) {
	authHome(t)
	out, err := login(t, fakegitlab.Token+"\n", "gitlab.com")
	if err != nil || !strings.Contains(out, "gitlab.com (gitlab)") {
		t.Fatalf("%v\n%s", err, out)
	}
	if tok, _ := token.FileToken("gitlab.com"); tok != fakegitlab.Token {
		t.Errorf("%q", tok)
	}
	if tok, _ := token.FileToken("github.com"); tok != "" {
		t.Errorf("another host's file was written: %q", tok)
	}
	if _, err := login(t, "wrong\n", "gitlab.com"); err == nil {
		t.Error("a token GitLab turns away was kept")
	}
}

// an unknown host is probed with the token: GitLab's /user, then GitHub Enterprise's
func TestAuthLogin_UnknownHostIsProbedWithTheToken(t *testing.T) {
	authHome(t)
	probe := fakegh.NewProbe()
	probe.GitLabUser("git.example.org", "glpat-1", "gina")
	probe.GHEUser("ghe3.example.org", "ghp-1", "gary")
	probe.Up("plain.example.org")
	old := provider.ProbeClient
	provider.ProbeClient = probe.Client()
	t.Cleanup(func() { provider.ProbeClient = old })

	out, err := login(t, "glpat-1\n", "git.example.org")
	if err != nil || !strings.Contains(out, "git.example.org (gitlab) as gina") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err = login(t, "ghp-1\n", "ghe3.example.org"); err != nil || !strings.Contains(out, "ghe3.example.org (github) as gary") {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, host := range []string{"git.example.org", "ghe3.example.org"} {
		if tok, _ := token.FileToken(host); tok == "" {
			t.Errorf("no token kept for %s", host)
		}
	}
	// neither API answers, or the token is no one's: nothing is kept
	if _, err = login(t, "x\n", "plain.example.org"); err == nil {
		t.Error("a host with no supported API was logged in to")
	}
	if _, err = login(t, "bad\n", "git.example.org"); err == nil {
		t.Error("a token the host turns away was kept")
	}
	if tok, _ := token.FileToken("git.example.org"); tok != "glpat-1" {
		t.Errorf("the refused token replaced the kept one: %q", tok)
	}
	if _, err = login(t, "x\n", "host:8443"); err == nil {
		t.Error("a host with a port was taken")
	}
	// the token is read from stdin, never from the command line
	if _, err = login(t, "x\n", "git.example.org", "extra"); err == nil {
		t.Error("a second argument was taken")
	}
}

// status lists each host with a token, with its provider and where the token came from
func TestAuthStatus_ListsEachHostWithAToken(t *testing.T) {
	authHome(t)
	if _, err := token.Save("github.com", fakegh.Token); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITLAB_TOKEN", fakegitlab.Token)

	cmd, out := authCmd(t, "status")
	if err := runAuthStatus(cmd, nil); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"github.com (github): logged in as tester", "gitlab.com (gitlab): logged in as tester", "GITLAB_TOKEN"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q is not in:\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), fakegitlab.Token) || strings.Contains(out.String(), fakegh.Token) {
		t.Errorf("status printed a token:\n%s", out)
	}

	// a token a host turns away fails status, naming where it came from
	t.Setenv("GITLAB_TOKEN", "wrong")
	cmd, out = authCmd(t, "status", "gitlab.com")
	if err := runAuthStatus(cmd, []string{"gitlab.com"}); err == nil || !strings.Contains(out.String(), "GITLAB_TOKEN") {
		t.Errorf("%v\n%s", err, out)
	}
}

// with no token anywhere a token is not needed
func TestAuthStatus_NoToken(t *testing.T) {
	authHome(t)
	cmd, out := authCmd(t, "status")
	if err := runAuthStatus(cmd, nil); err != nil || !strings.Contains(out.String(), "anonymous") {
		t.Errorf("status with no token: %v\n%s", err, out)
	}
	cmd, out = authCmd(t, "status", "gitlab.com")
	if err := runAuthStatus(cmd, []string{"gitlab.com"}); err != nil || !strings.Contains(out.String(), "gitlab.com: no token") {
		t.Errorf("%v\n%s", err, out)
	}
}

// the environment comes before the kept token, and logout leaves it alone
func TestAuth_EnvComesFirstAndLogoutRemovesOnlyTheFile(t *testing.T) {
	authHome(t)
	t.Setenv("GH_TOKEN", fakegh.Token)
	if _, err := token.Save("github.com", "kept"); err != nil {
		t.Fatal(err)
	}
	if _, err := token.Save("gitlab.com", "other"); err != nil {
		t.Fatal(err)
	}
	if tok, src := token.Lookup("github.com", token.GitHub); tok != fakegh.Token || src.Name != "GH_TOKEN" {
		t.Errorf("got %q from %s, want GH_TOKEN's", tok, src)
	}
	cmd, out := authCmd(t, "logout")
	if err := runAuthLogout(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tokenPath(t, "github.com")); !os.IsNotExist(err) {
		t.Errorf("token file still there: %v", err)
	}
	if _, err := os.Stat(tokenPath(t, "gitlab.com")); err != nil {
		t.Errorf("another host's token went with it: %v", err)
	}
	if !strings.Contains(out.String(), "GH_TOKEN is still set") {
		t.Errorf("logout says GH_TOKEN is still in use:\n%s", out)
	}

	cmd, out = authCmd(t, "logout", "gitlab.com")
	if err := runAuthLogout(cmd, []string{"gitlab.com"}); err != nil || !strings.Contains(out.String(), "logged out of gitlab.com") {
		t.Errorf("%v\n%s", err, out)
	}
	cmd, out = authCmd(t, "logout", "gitlab.com")
	if err := runAuthLogout(cmd, []string{"gitlab.com"}); err != nil || !strings.Contains(out.String(), "nothing to remove") {
		t.Errorf("%v\n%s", err, out)
	}
}

// for a host whose provider is not known, either provider's applicable variables are reported; the Enterprise ones only
// for GH_HOST's host
func TestAuth_UnknownProviderReportsEitherProvidersVariables(t *testing.T) {
	authHome(t)
	t.Setenv("GH_HOST", "ghe9.example.org")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ent")

	cmd, out := authCmd(t, "logout", "ghe9.example.org")
	if err := runAuthLogout(cmd, []string{"ghe9.example.org"}); err != nil || !strings.Contains(out.String(), "GH_ENTERPRISE_TOKEN is still set") {
		t.Errorf("%v\n%s", err, out)
	}
	cmd, out = authCmd(t, "logout", "other.example.org")
	if err := runAuthLogout(cmd, []string{"other.example.org"}); err != nil || strings.Contains(out.String(), "still set") {
		t.Errorf("another host has no such variable: %v\n%s", err, out)
	}

	probe := fakegh.NewProbe()
	probe.GHEUser("ghe9.example.org", "ent", "gary")
	old := provider.ProbeClient
	provider.ProbeClient = probe.Client()
	t.Cleanup(func() { provider.ProbeClient = old })
	cmd, out = authCmd(t, "status")
	if err := runAuthStatus(cmd, nil); err != nil || !strings.Contains(out.String(), "ghe9.example.org (github): logged in as gary, with the token from GH_ENTERPRISE_TOKEN") {
		t.Errorf("%v\n%s", err, out)
	}
}
