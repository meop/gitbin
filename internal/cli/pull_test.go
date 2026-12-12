package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
)

// pull says what it did to wedge and each registry source on a line of its own, labelled, with no blank line between.
// A registry source's version is a digest of its files.
func TestRunRefresh_SaysEachThingOnALineOfItsOwn(t *testing.T) {
	withHome(t)
	writeSettings(t, &config.Settings{RegistrySources: []string{"github.com/meop/gitbin-config"}})
	fakeAPI(t).Files["meop/gitbin-config"] = map[string][]byte{"registry.toml": []byte("[pkg.fzf]\nsource = \"github.com/junegunn/fzf\"\n")}
	serveWedgeRelease(t, "2.0.0", fakeMalletBody)

	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })
	if err := runPull(nil, nil); err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	want := []string{
		"vendor - wedge: asset fetching [",
		"✓ vendor - wedge: installed [2.0.0]",
		"registry - github.com/meop/gitbin-config: asset fetching [registry.toml]...",
		"✓ registry - github.com/meop/gitbin-config: installed [",
	}
	if len(lines) != len(want) {
		t.Fatalf("refresh printed %d lines, want %d:\n%s", len(lines), len(want), buf.String())
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w) {
			t.Errorf("line %d is %q, want it to start %q", i+1, lines[i], w)
		}
	}
}
