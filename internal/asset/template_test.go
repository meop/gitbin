package asset

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/provider"
)

// the first and the last spelling of this system's os in asset names
func hostOS() (first, last string) {
	o, a := hostSpellings()
	_ = a
	return o[0], o[len(o)-1]
}

func hostArch() (first, last string) {
	_, a := hostSpellings()
	return a[0], a[len(a)-1]
}

func TestTemplatize(t *testing.T) {
	os1, os2 := hostOS()
	ar1, ar2 := hostArch()
	for _, c := range []struct{ name, version, pkg, want string }{
		{"jq-1.7.1-" + os1 + "-" + ar1, "1.7.1", "jq", "jq-{version}-{os}-{arch}"},
		{"jq-" + os1 + "-" + ar1, "1.7.1", "jq", "jq-{os}-{arch}"},
		{"yq_" + os2 + "_" + ar2, "4.40.5", "yq", "yq_{os}_{arch}"},
		{"tool-v1.7.1-" + os1 + "-" + ar1 + ".tar.gz", "1.7.1", "tool", "tool-v{version}-{os}-{arch}.tar.gz"},
		{"llama-b12858-bin-" + os1 + "-" + ar1 + ".zip", "12858", "llama.cpp", "llama-b{version}-bin-{os}-{arch}.zip"},
		{"tool-1.7.1.tar.gz", "1.7.1", "tool", "tool-{version}.tar.gz"},
		{"tool-1.7.10-" + os1 + ".tar.gz", "1.7.1", "tool", "tool-1.7.10-{os}.tar.gz"},
		{"tool-11.7.1-" + os1 + ".tar.gz", "1.7.1", "tool", "tool-11.7.1-{os}.tar.gz"},
		{"nightly-tag.txt", "1.7.1", "tool", "nightly-tag.txt"},
		{"tool-1.7.1/bin/tool-" + os1, "1.7.1", "tool", "tool-{version}/bin/tool-{os}"},
		{"Tool-" + strings.ToUpper(os1), "1.0.0", "tool", "Tool-{os}"},
	} {
		got := Templatize(c.name, c.version, c.pkg)
		if got != c.want {
			t.Errorf("Templatize(%q, %q) = %q, want %q", c.name, c.version, got, c.want)
		}
		if HasPlaceholder(got) && !MatchTemplate(got, c.version, c.name) {
			t.Errorf("%q does not give back %q", got, c.name)
		}
	}
}

func TestMatchTemplate(t *testing.T) {
	os1, os2 := hostOS()
	ar1, ar2 := hostArch()
	tmpl := "tool-{version}-{os}-{arch}.tar.gz"
	for _, name := range []string{
		"tool-2.0.0-" + os1 + "-" + ar1 + ".tar.gz",
		"Tool-2.0.0-" + os2 + "-" + ar2 + ".tar.gz",
	} {
		if !MatchTemplate(tmpl, "2.0.0", name) {
			t.Errorf("%q is %s at 2.0.0", name, tmpl)
		}
	}
	for _, name := range []string{
		"tool-2.0.1-" + os1 + "-" + ar1 + ".tar.gz",
		"tool-2.0.0-" + os1 + "-" + ar1 + ".zip",
		"tool-2.0.0-" + os1 + ".tar.gz",
		"tool-2.0.0-plan9-" + ar1 + ".tar.gz",
	} {
		if MatchTemplate(tmpl, "2.0.0", name) {
			t.Errorf("%q is not %s at 2.0.0", name, tmpl)
		}
	}
	if !MatchTemplate("jq-{version}", "1.8.1", "jq-1.8.1") || MatchTemplate("jq-{version}", "1.8.1", "jq-1.8.0") {
		t.Error("a template with only a version")
	}
}

func TestTemplatizeAll_KeepsNil(t *testing.T) {
	if got := TemplatizeAll(nil, "1.0.0", "x"); got != nil {
		t.Errorf("%v", got)
	}
	if got := TemplatizeAll([]string{"x-1.0.0"}, "1.0.0", "x"); fmt.Sprint(got) != "[x-{version}]" {
		t.Errorf("%v", got)
	}
}

// with nobody to ask, a prompt is answered only where there is no choice, and otherwise is an error that names what is on offer
func TestUnattended_PromptsNeverWait(t *testing.T) {
	ui.SetNonInteractive(true)
	t.Cleanup(func() { ui.SetNonInteractive(false) })
	if !Unattended() {
		t.Fatal("--non-interactive is unattended")
	}

	one := provider.Asset{Name: "tool-" + runtime.GOOS + ".tar.gz"}
	got, err := PromptAssetsMulti(AssetCandidates{Compatible: []provider.Asset{one}}, "tool")
	if err != nil || len(got) != 1 || got[0].Name != one.Name {
		t.Errorf("the only asset is taken: %v, %v", got, err)
	}
	two := provider.Asset{Name: "tool-extra.tar.gz"}
	_, err = PromptAssetsMulti(AssetCandidates{Compatible: []provider.Asset{one, two}}, "tool")
	if err == nil || !strings.Contains(err.Error(), "tool:") || !strings.Contains(err.Error(), one.Name) || !strings.Contains(err.Error(), two.Name) {
		t.Errorf("%v", err)
	}
	if _, err := PromptFromCandidates(AssetCandidates{Compatible: []provider.Asset{one, two}}, "tool"); err == nil {
		t.Error("a pick between two is an error")
	}
	if got, err := PromptAssetsMulti(AssetCandidates{Chosen: one}, "tool"); err != nil || len(got) != 1 {
		t.Errorf("a chosen asset is taken: %v, %v", got, err)
	}

	bins := []BinCandidate{{BinName: "uv"}, {BinName: "uvx"}, {BinName: "other"}}
	if _, err := SelectBins(bins, "uv"); err == nil || !strings.Contains(err.Error(), "uv:") || !strings.Contains(err.Error(), "uv, uvx, other") {
		t.Errorf("executables are the user's to pick, even ones named for the package: %v", err)
	}
	if _, err := SelectBins([]BinCandidate{{BinName: "a"}, {BinName: "b"}}, "tool"); err == nil || !strings.Contains(err.Error(), "a, b") {
		t.Errorf("several executables are a choice: %v", err)
	}
	if sel, err := SelectBins([]BinCandidate{{BinName: "tool-linux-amd64"}}, "tool"); err != nil || len(sel) != 1 {
		t.Errorf("the only executable is taken: %v, %v", sel, err)
	}

	names, err := PromptBinNames([]string{"a"}, []string{"a"}, map[string]string{}, "tool")
	if err != nil || names[0] != "a" {
		t.Errorf("%v, %v", names, err)
	}
	if _, err := PromptBinNames([]string{"a"}, []string{"a"}, map[string]string{"a": "other"}, "tool"); err == nil {
		t.Error("a name taken by another package needs another name")
	}
	fonts := []FontCandidate{{FontName: "A.ttf"}, {FontName: "B.ttf"}}
	if _, err := SelectFonts(fonts, "hack"); err == nil || !strings.Contains(err.Error(), "hack:") || !strings.Contains(err.Error(), "A.ttf, B.ttf") {
		t.Errorf("several fonts are a choice that names them: %v", err)
	}
	if sel, err := SelectFonts(fonts[:1], "hack"); err != nil || len(sel) != 1 {
		t.Errorf("the only font is taken: %v, %v", sel, err)
	}
}

// output shows a template as the file it names, never its placeholders
func TestShown(t *testing.T) {
	tmpl := Templatize("jq-1.7.1-"+hostName(), "1.7.1", "jq")
	if !HasPlaceholder(tmpl) {
		t.Skip("no host spelling to templatize on this platform")
	}
	if got := Shown(tmpl, "1.7.1", []string{"other", "jq-1.7.1-" + hostName()}); got != "jq-1.7.1-"+hostName() {
		t.Errorf("by the files there: %q", got)
	}
	if got := Shown(tmpl, "1.7.1", []string{"jq-b12774-" + hostName()}); got != "jq-b12774-"+hostName() {
		t.Errorf("by a pointer's other version: %q", got)
	}
	if got := Shown(tmpl, "1.7.1", nil); HasPlaceholder(got) {
		t.Errorf("with no files, still no placeholders: %q", got)
	}
	if got := Shown("plain.tar.gz", "1", nil); got != "plain.tar.gz" {
		t.Errorf("%q", got)
	}
}

func hostName() string {
	o, a := hostSpellings()
	return o[0] + "-" + a[0]
}
