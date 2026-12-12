package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/fakegitlab"
)

func sumOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// installEnv is a home with wedge in place, and -y.
func installEnv(t *testing.T) *sourcesEnv {
	t.Helper()
	e := newSourcesEnv(t)
	serveFakeMallet(t)
	setYes(true)
	t.Cleanup(func() { setYes(false); skipHashCheck = false })
	ui.SetInput(strings.NewReader(strings.Repeat("\n", 20)))
	return e
}

func installed(t *testing.T, name string) bool {
	t.Helper()
	m, err := config.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	_, ok := m.Extracts[name]
	return ok
}

// a GitLab release's checksums.txt is checked against the download
func TestAddFromGitLab_ChecksumsAreChecked(t *testing.T) {
	e := installEnv(t)
	gl := fakeGL(t)

	cases := []struct {
		name    string
		sums    func(file string, body []byte) string
		wantErr string
	}{
		{"ok", func(f string, b []byte) string { return sumOf(b) + "  " + f + "\n" }, ""},
		{"binary mode ok", func(f string, b []byte) string { return sumOf(b) + " *" + f + "\n" }, ""},
		{"mismatch", func(f string, b []byte) string { return strings.Repeat("0", 64) + "  " + f + "\n" }, "got "},
		{"not listed", func(f string, b []byte) string { return strings.Repeat("0", 64) + "  other.tar.gz\n" }, ""},
	}
	for i, c := range cases {
		project := fmt.Sprintf("grp/tool%d", i)
		pkg := fmt.Sprintf("tool%d", i)
		file, body := toolArchive(t, pkg)
		gl.AddRelease(project, fakegitlab.Release{Tag: "v1.0.0", Assets: []fakegitlab.Asset{
			{Name: file, Body: body}, {Name: "checksums.txt", Body: []byte(c.sums(file, body))}}})
		e.out.Reset()
		err := runAdd(cmdWithContext(), []string{"gitlab.com/" + project})
		if c.wantErr == "" {
			if err != nil || !installed(t, pkg) {
				t.Errorf("%s: %v installed=%v\n%s", c.name, err, installed(t, pkg), e.out)
			}
			continue
		}
		if err == nil || !strings.Contains(e.out.String(), c.wantErr) || installed(t, pkg) {
			t.Errorf("%s: a download that does not match its checksum was installed: %v\n%s", c.name, err, e.out)
		}
	}

	// a release that publishes no list stays installable
	file, body := toolArchive(t, "nosums")
	gl.AddRelease("grp/nosums", fakegitlab.Release{Tag: "v1.0.0", Assets: []fakegitlab.Asset{{Name: file, Body: body}}})
	if err := runAdd(cmdWithContext(), []string{"gitlab.com/grp/nosums"}); err != nil || !installed(t, "nosums") {
		t.Errorf("no checksum list: %v\n%s", err, e.out)
	}
}

// with the hash check skipped a bad checksum is let through, and the list is not even read
func TestAddFromGitLab_SkipHashCheck(t *testing.T) {
	e := installEnv(t)
	gl := fakeGL(t)
	file, body := toolArchive(t, "tool")
	gl.AddRelease("grp/tool", fakegitlab.Release{Tag: "v1.0.0", Assets: []fakegitlab.Asset{
		{Name: file, Body: body}, {Name: "checksums.txt", Body: []byte(strings.Repeat("0", 64) + "  " + file + "\n")}}})
	skipHashCheck = true
	if err := runAdd(cmdWithContext(), []string{"gitlab.com/grp/tool"}); err != nil || !installed(t, "tool") {
		t.Fatalf("%v\n%s", err, e.out)
	}
	for _, c := range gl.Calls() {
		if strings.Contains(c, "/dl/") && strings.HasSuffix(c, "checksums.txt") {
			t.Errorf("the checksum list was read: %v", gl.Calls())
		}
	}
}

// GitHub's own digest is the checksum there, and a mismatch fails the install
func TestAddFromGitHub_DigestMismatchFails(t *testing.T) {
	e := installEnv(t)
	file, body := toolArchive(t, "tool")
	e.gh.AddRelease("org/tool", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: file, Body: body, Digest: "sha256:" + strings.Repeat("0", 64)}}})
	e.gh.AddRelease("org/good", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: file, Body: body, Digest: "sha256:" + sumOf(body)}}})
	if err := runAdd(cmdWithContext(), []string{"github.com/org/tool"}); err == nil || installed(t, "tool") {
		t.Errorf("a mismatched digest was installed: %v\n%s", err, e.out)
	}
	if err := runAdd(cmdWithContext(), []string{"github.com/org/good"}); err != nil || !installed(t, "good") {
		t.Errorf("%v\n%s", err, e.out)
	}
}

// a pointer release is followed on GitLab as on GitHub: the latest has only
// nightly-tag.txt, and the assets are the named tag's
func TestAddFromGitLab_PointerRelease(t *testing.T) {
	e := installEnv(t)
	gl := fakeGL(t)
	writeRegistryTOML(t, "[pkg.tool]\nsource = \"gitlab.com/grp/tool\"\npointer = \"nightly-tag.txt\"\n")
	file, body := toolArchive(t, "tool")
	gl.AddRelease("grp/tool", fakegitlab.Release{Tag: "b1234", Assets: []fakegitlab.Asset{{Name: file, Body: body}}})
	gl.AddRelease("grp/tool", fakegitlab.Release{Tag: "v0.2.0", Assets: []fakegitlab.Asset{{Name: "nightly-tag.txt", Body: []byte("b1234\n")}}})

	if err := runAdd(cmdWithContext(), []string{"gitlab.com/grp/tool"}); err != nil || !installed(t, "tool") {
		t.Fatalf("%v\n%s", err, e.out)
	}
	m, _ := config.LoadManifest()
	if got := m.Extracts["tool"]; !strings.Contains(e.out.String(), "0.2.0") || got.Version == "" {
		t.Errorf("%+v\n%s", got, e.out)
	}
}

// org/project that exists on github.com and gitlab.com is a numbered pick in host order, and -y takes GitHub's
func TestChooseSource_GitHubAndGitLabAreANumberedPick(t *testing.T) {
	e := newSourcesEnv(t)
	e.gh.AddRelease("org/tool", release("v1.0.0"))
	fakeGL(t).AddRelease("org/tool", fakegitlab.Release{Tag: "v2.0.0"})
	ci := e.init(t)

	ui.SetInput(strings.NewReader("2\n"))
	p, err := chooseSource(context.Background(), ci, "org/tool", "")
	if err != nil || p.source != "gitlab.com/org/tool" || p.release == nil || p.release.TagName != "v2.0.0" {
		t.Fatalf("%+v, %v", p, err)
	}
	out := e.out.String()
	i1, i2 := strings.Index(out, "1) github.com/org/tool 1.0.0"), strings.Index(out, "2) gitlab.com/org/tool 2.0.0")
	if i1 < 0 || i2 < i1 {
		t.Errorf("rows in host order:\n%s", out)
	}

	setYes(true)
	t.Cleanup(func() { setYes(false) })
	if p, err := chooseSource(context.Background(), ci, "org/tool", ""); err != nil || p.source != "github.com/org/tool" {
		t.Errorf("-y takes the first row: %+v, %v", p, err)
	}

	// only on gitlab.com: that one, with no pick
	fakeGL(t).AddRelease("only/gl", fakegitlab.Release{Tag: "v1.0.0"})
	if p, err := chooseSource(context.Background(), ci, "only/gl", ""); err != nil || p.source != "gitlab.com/only/gl" {
		t.Errorf("%+v, %v", p, err)
	}
}

// a floating add asks each provider for its latest release alone, never for the list; a pin lists
func TestAdd_FloatingUsesTheLatestEndpoint(t *testing.T) {
	e := installEnv(t)
	gl := fakeGL(t)
	isList := func(c string) bool { return strings.HasSuffix(c, "/releases") || strings.Contains(c, "/releases?") }
	lists := func(calls []string) int {
		n := 0
		for _, c := range calls {
			if isList(c) {
				n++
			}
		}
		return n
	}
	for _, name := range []string{"ghtool", "gltool"} {
		file, body := toolArchive(t, name)
		assets := []fakegh.Asset{{Name: file, Body: body, Digest: "sha256:" + sumOf(body)}}
		e.gh.AddRelease("org/"+name, fakegh.Release{Tag: "v1.0.0", Assets: assets})
		e.gh.AddRelease("org/"+name, fakegh.Release{Tag: "v2.0.0", Assets: assets})
		gl.AddRelease("org/"+name, fakegitlab.Release{Tag: "v1.0.0", Assets: []fakegitlab.Asset{{Name: file, Body: body}}})
		gl.AddRelease("org/"+name, fakegitlab.Release{Tag: "v2.0.0", Assets: []fakegitlab.Asset{{Name: file, Body: body}}})
	}
	if err := runAdd(cmdWithContext(), []string{"github.com/org/ghtool"}); err != nil || !installed(t, "ghtool") {
		t.Fatalf("%v\n%s", err, e.out)
	}
	if err := runAdd(cmdWithContext(), []string{"gitlab.com/org/gltool"}); err != nil || !installed(t, "gltool") {
		t.Fatalf("%v\n%s", err, e.out)
	}
	if n := lists(e.gh.Calls()) + lists(gl.Calls()); n != 0 {
		t.Errorf("a floating add listed releases: %v %v", e.gh.Calls(), gl.Calls())
	}
}
