package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/golie/ui"
)

func runAs(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("gitbin"), 0755); err != nil {
		t.Fatal(err)
	}
	orig := self.Path
	self.Path = func() (string, error) { return path, nil }
	t.Cleanup(func() { self.Path = orig })
}

// runInstalled is runAs for the copy in the test home's bin dir, the one upgrade replaces.
func runInstalled(t *testing.T) {
	t.Helper()
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	runAs(t, filepath.Join(binDir, exeName(binGitbin)))
}

func serveGitbinReleases(t *testing.T, tag string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			http.Redirect(w, r, "/tag/"+tag, http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	orig := self.ReleasesURL
	self.ReleasesURL = srv.URL + "/"
	t.Cleanup(func() { self.ReleasesURL = orig })
}

// upgrade needs no gh, which is when a broken gitbin most needs to replace itself.
func TestRunUpgrade_NeedsNoGH(t *testing.T) {
	withHome(t)
	runInstalled(t)
	t.Setenv("PATH", t.TempDir())
	writeSettings(t, &config.Settings{})
	serveGitbinReleases(t, "v"+version)

	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })

	if err := runUpgrade(cmdWithContext(), nil); err != nil {
		t.Fatalf("upgrade needed something it should not have: %v", err)
	}
	if got := buf.String(); got != msgGitbinUpToDate+"\n" {
		t.Errorf("expected the single up-to-date line, got %q", got)
	}
}

func TestRunUpgrade_FailsWhenTheReleasePageCannotBeRead(t *testing.T) {
	withHome(t)
	runInstalled(t)
	writeSettings(t, &config.Settings{})

	if err := runUpgrade(cmdWithExpiredContext(), nil); err == nil {
		t.Fatal("expected an error when the release page cannot be read")
	}
}

// gitbin's vendored toolchain is not an upgrade component, not even as an up-to-date row.
func TestRunUpgrade_OnlyGitbinIsAComponent(t *testing.T) {
	withHome(t)
	runInstalled(t)
	writeSettings(t, &config.Settings{})
	serveGitbinReleases(t, "v9.9.9")

	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })

	setDryRun(true)
	defer func() { setDryRun(false) }()

	if err := runUpgrade(cmdWithContext(), nil); err != nil {
		t.Fatal(err)
	}

	out := buf.String()
	if !strings.Contains(out, binGitbin) || !strings.Contains(out, "9.9.9") {
		t.Errorf("expected gitbin's own update in the gate table, got:\n%s", out)
	}
	if strings.Contains(out, binWedge) || strings.Contains(out, "gh ") {
		t.Errorf("only gitbin may surface in upgrade, got:\n%s", out)
	}
}

// A gitbin running from anywhere but ~/.gitbin/bin was placed by something else, so upgrading it is refused before any
// request.
func TestRunUpgrade_RefusesAGitbinItsInstallerDidNotPlace(t *testing.T) {
	for name, alsoInstalled := range map[string]bool{"alone": false, "beside an installed copy": true} {
		t.Run(name, func(t *testing.T) {
			withHome(t)
			if alsoInstalled {
				runInstalled(t)
			}
			elsewhere := filepath.Join(t.TempDir(), exeName(binGitbin))
			runAs(t, elsewhere)
			writeSettings(t, &config.Settings{})

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("a gitbin that will not be replaced asked for %s", r.URL.Path)
			}))
			t.Cleanup(srv.Close)
			orig := self.ReleasesURL
			self.ReleasesURL = srv.URL + "/"
			t.Cleanup(func() { self.ReleasesURL = orig })

			var buf bytes.Buffer
			ui.SetOutput(&buf)
			t.Cleanup(func() { ui.SetOutput(os.Stdout) })

			if err := runUpgrade(cmdWithContext(), nil); err != errSilent {
				t.Fatalf("runUpgrade = %v, want the refusal", err)
			}
			if got, want := strings.TrimSpace(buf.String()), "✗ "+binGitbin+": cannot upgrade itself, running from "+elsewhere; got != want {
				t.Errorf("expected the single refusal line %q, got:\n%s", want, got)
			}
			if got, _ := os.ReadFile(elsewhere); string(got) != "gitbin" {
				t.Errorf("a gitbin the installer did not place was replaced: %q", got)
			}
		})
	}
}
