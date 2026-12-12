package cli

import (
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
)

// rawTool is a release asset that is itself the executable: tool-1.7.1-linux-amd64.
func rawTool(name, ver string) (file string, body []byte) {
	body = []byte("\x7fELF-bin")
	switch runtime.GOOS {
	case "darwin":
		body = []byte{0xcf, 0xfa, 0xed, 0xfe, 'b', 'i', 'n'}
	case "windows":
		body = []byte("MZ-bin")
	}
	file = fmt.Sprintf("%s-%s-%s-%s", name, ver, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	return file, body
}

// restOnly has update checks asked by REST, as with no token.
func restOnly(t *testing.T, e *sourcesEnv) {
	t.Helper()
	t.Setenv("GH_TOKEN", "")
	e.gh.Open = true
}

func shimOf(name string) string {
	return exeName(name)
}

// the asset and the bin are kept as templates, and a sync to the next release finds both by them
func TestAddThenSync_AssetAndBinAreTemplates(t *testing.T) {
	e := installEnv(t)
	file, body := rawTool("jq", "1.7.1")
	e.gh.AddRelease("org/jq", fakegh.Release{Tag: "v1.7.1", Assets: []fakegh.Asset{{Name: file, Body: body}}})

	if err := runAdd(cmdWithContext(), []string{"org/jq"}); err != nil {
		t.Fatalf("%v\n%s", err, e.out)
	}
	restOnly(t, e)
	m, _ := config.LoadManifest()
	got := m.Extracts["jq"]
	wantAsset := "jq-{version}-{os}-{arch}" + exeSuffix()
	if len(got.Assets) != 1 || got.Assets[0] != wantAsset {
		t.Fatalf("assets %v, want %s\n%s", got.Assets, wantAsset, e.out)
	}
	if onlyBin(got.Bin) != wantAsset {
		t.Errorf("the executable is kept as a template too: %v", got.Bin)
	}
	if got.Version != "1.7.1" {
		t.Errorf("version %q", got.Version)
	}

	file2, body2 := rawTool("jq", "1.8.0")
	e.gh.AddRelease("org/jq", fakegh.Release{Tag: "v1.8.0", Assets: []fakegh.Asset{{Name: file2, Body: body2}, {Name: "jq-1.8.0.tar.gz", Body: []byte("source")}}})
	e.out.Reset()
	// any prompt would read this empty input and fail
	ui.SetInput(strings.NewReader(""))
	if err := runSync(cmdWithContext(), nil, false); err != nil {
		t.Fatalf("%v\n%s", err, e.out)
	}
	m, _ = config.LoadManifest()
	got = m.Extracts["jq"]
	if got.Version != "1.8.0" || got.Tag != "v1.8.0" {
		t.Fatalf("%+v\n%s", got, e.out)
	}
	if len(got.Assets) != 1 || got.Assets[0] != wantAsset || onlyBin(got.Bin) != wantAsset {
		t.Errorf("assets %v bin %v", got.Assets, got.Bin)
	}
}

// a manifest with plain asset names is still found by the hint
func TestSync_PlainAssetNamesFallBackToTheHint(t *testing.T) {
	e := installEnv(t)
	file, body := rawTool("jq", "1.7.1")
	e.gh.AddRelease("org/jq", fakegh.Release{Tag: "v1.7.1", Assets: []fakegh.Asset{{Name: file, Body: body}}})
	if err := runAdd(cmdWithContext(), []string{"org/jq"}); err != nil {
		t.Fatalf("%v\n%s", err, e.out)
	}
	restOnly(t, e)
	m, _ := config.LoadManifest()
	got := m.Extracts["jq"]
	got.Assets = []string{file}
	got.Bin = map[string]string{shimOf("jq"): file}
	m.Extracts["jq"] = got
	writeManifest(t, m)

	file2, body2 := rawTool("jq", "1.8.0")
	e.gh.AddRelease("org/jq", fakegh.Release{Tag: "v1.8.0", Assets: []fakegh.Asset{{Name: file2, Body: body2}}})
	ui.SetInput(strings.NewReader(""))
	if err := runSync(cmdWithContext(), nil, false); err != nil {
		t.Fatalf("%v\n%s", err, e.out)
	}
	m, _ = config.LoadManifest()
	if got := m.Extracts["jq"]; got.Version != "1.8.0" || len(got.Assets) != 1 || !strings.Contains(got.Assets[0], "{version}") {
		t.Errorf("an old manifest comes out as a templated one: %+v\n%s", got, e.out)
	}
}

// a project's only executable keeps its file's name unattended; renaming it is the prompt's
func TestAdd_TheOnlyExecutableKeepsItsName(t *testing.T) {
	e := installEnv(t)
	file, body := rawTool("yq", "4.40.5")
	e.gh.AddRelease("org/yq", fakegh.Release{Tag: "v4.40.5", Assets: []fakegh.Asset{{Name: file, Body: body}}})
	if err := runAdd(cmdWithContext(), []string{"org/yq"}); err != nil {
		t.Fatalf("%v\n%s", err, e.out)
	}
	m, _ := config.LoadManifest()
	if _, ok := m.Extracts["yq"].Bin[shimOf("yq")]; ok || len(m.Extracts["yq"].Bin) != 1 {
		t.Errorf("%v\n%s", m.Extracts["yq"].Bin, e.out)
	}
}

// a registry entry's tag says how its project names its tags, for an exact pin and for the latest
func TestAdd_RegistryTagTemplate(t *testing.T) {
	e := installEnv(t)
	writeRegistryTOML(t, "[pkg.jq]\nsource = \"github.com/org/jq\"\ntag = \"jq-{version}\"\n")
	file, body := rawTool("jq", "1.7.1")
	e.gh.AddRelease("org/jq", fakegh.Release{Tag: "jq-1.7.0", Assets: []fakegh.Asset{{Name: "jq-1.7.0-" + strings.TrimPrefix(file, "jq-1.7.1-"), Body: body}}})
	e.gh.AddRelease("org/jq", fakegh.Release{Tag: "jq-1.7.1", Assets: []fakegh.Asset{{Name: file, Body: body}}})

	if err := runAdd(cmdWithContext(), []string{"jq"}); err != nil {
		t.Fatalf("%v\n%s", err, e.out)
	}
	m, _ := config.LoadManifest()
	if got := m.Extracts["jq"]; got.Tag != "jq-1.7.1" || got.Version != "1.7.1" {
		t.Errorf("%+v\n%s", got, e.out)
	}

	if err := runAdd(cmdWithContext(), []string{"jq@1.7.0"}); err != nil {
		t.Fatalf("%v\n%s", err, e.out)
	}
	m, _ = config.LoadManifest()
	if got := m.Extracts["jq@1.7.0"]; got.Tag != "jq-1.7.0" {
		t.Errorf("an exact pin is the template's tag: %+v\n%s", got, e.out)
	}
}

// a project with no entry has v{version} tags or bare ones; neither needs a registry entry, and what is
// neither is told how to be found
func TestAdd_NoRegistryEntryIsTheDefaultTemplate(t *testing.T) {
	e := installEnv(t)
	file, body := rawTool("jq", "16.0.0")
	e.gh.AddRelease("org/other", fakegh.Release{Tag: "rel-16.0.0", Assets: []fakegh.Asset{{Name: file, Body: body}}})
	err := runAdd(cmdWithContext(), []string{"org/other"})
	if err == nil || installed(t, "other") {
		t.Fatalf("%v\n%s", err, e.out)
	}
	if !strings.Contains(e.out.String(), `no release tag matches "v{version}" or "{version}" (latest is "rel-16.0.0"); add a registry entry with tag = "rel-{version}"`) {
		t.Errorf("%s", e.out)
	}
}

// a project that tags its releases bare is installed for the latest, an exact pin and a range pin
func TestAdd_BareTagsFallBackFromTheV(t *testing.T) {
	e := installEnv(t)
	for _, ver := range []string{"14", "150.0.0", "15.1.0", "15.2.0", "16.0.0"} {
		file, body := rawTool("bare", ver)
		e.gh.AddRelease("org/bare", fakegh.Release{Tag: ver, Assets: []fakegh.Asset{{Name: file, Body: body}}})
	}
	for _, c := range []struct{ arg, key, tag string }{
		{"org/bare", "bare", "16.0.0"},
		{"org/bare@15.1.0", "bare@15.1.0", "15.1.0"},
		{"org/bare@15", "bare@15", "15.2.0"},
		{"org/bare@14", "bare@14", "14"},
	} {
		if err := runAdd(cmdWithContext(), []string{c.arg}); err != nil {
			t.Fatalf("%s: %v\n%s", c.arg, err, e.out)
		}
		m, _ := config.LoadManifest()
		if got := m.Extracts[c.key]; got.Tag != c.tag {
			t.Errorf("%s: %+v\n%s", c.arg, got, e.out)
		}
	}
}

// a project whose host latest is v-tagged is one request, and asks for no tags
func TestAdd_VTagsLatestIsOneRequest(t *testing.T) {
	e := installEnv(t)
	file, body := rawTool("vtool", "1.2.0")
	e.gh.AddRelease("org/vtool", fakegh.Release{Tag: "v1.2.0", Assets: []fakegh.Asset{{Name: file, Body: body}}})
	if err := runAdd(cmdWithContext(), []string{"org/vtool"}); err != nil {
		t.Fatalf("%v\n%s", err, e.out)
	}
	for _, call := range e.gh.Calls() {
		if strings.Contains(call, "matching-refs") {
			t.Errorf("a tag query for a latest the host answers: %v", e.gh.Calls())
		}
	}
	if n := countCalls(e.gh.Calls(), "/releases/latest"); n != 1 {
		t.Errorf("%d latest requests: %v", n, e.gh.Calls())
	}
}

func countCalls(calls []string, part string) int {
	n := 0
	for _, c := range calls {
		if strings.Contains(c, part) {
			n++
		}
	}
	return n
}

// with nobody to ask, an add takes the asset it has picked, and fails by naming what it could not choose between
func TestAdd_NeverBlocksOnAPrompt(t *testing.T) {
	e := installEnv(t)
	t.Cleanup(func() { ui.SetNonInteractive(false) })
	// stdin that never answers: a prompt that read it would wait forever
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	ui.SetInput(pr)
	ui.SetNonInteractive(true)
	setYes(false)

	file, body := toolArchive(t, "solo")
	e.gh.AddRelease("org/solo", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: file, Body: body}}})
	twin := strings.Replace(file, "solo-", "solo-extra-", 1)
	twinFile, _ := toolArchive(t, "twin")
	e.gh.AddRelease("org/twin", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: twinFile, Body: body}, {Name: strings.Replace(twinFile, "twin-", "twin-extra-", 1), Body: body}}})
	_ = twin

	run := func(args ...string) {
		t.Helper()
		done := make(chan struct{})
		go func() { _ = runAdd(cmdWithContext(), args); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("blocked\n%s", e.out)
		}
	}

	run("org/solo")
	if installed(t, "solo") || !strings.Contains(e.out.String(), "no terminal to answer from") {
		t.Errorf("with no --yes, the confirm is declined and says so:\n%s", e.out)
	}

	setYes(true)
	e.out.Reset()
	run("org/solo", "org/twin")
	if !installed(t, "solo") {
		t.Errorf("the one asset that fits is taken:\n%s", e.out)
	}
	out := e.out.String()
	if installed(t, "twin") || !strings.Contains(out, "twin: several assets fit to choose and nobody to ask") || !strings.Contains(out, twinFile) || !strings.Contains(out, "twin-extra-") {
		t.Errorf("a choice that is needed is an error that names the package and what is on offer:\n%s", out)
	}
}

func onlyBin(bin map[string]string) string {
	if len(bin) != 1 {
		return ""
	}
	for _, key := range bin {
		return key
	}
	return ""
}
