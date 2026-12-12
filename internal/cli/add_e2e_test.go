package cli

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"runtime"
	"strings"
	"testing"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/provider"
)

func toolArchive(t *testing.T, name string) (file string, body []byte) {
	t.Helper()
	exe := name
	// what discovery takes for an executable on this platform
	content := []byte("\x7fELF-bin")
	switch runtime.GOOS {
	case "darwin":
		content = []byte{0xcf, 0xfa, 0xed, 0xfe, 'b', 'i', 'n'}
	case "windows":
		content = []byte("MZ-bin")
	}
	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		exe += ".exe"
		zw := zip.NewWriter(&buf)
		f, _ := zw.Create(exe)
		_, _ = f.Write(content)
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return name + "-" + runtime.GOOS + "-" + runtime.GOARCH + ".zip", buf.Bytes()
	}
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: exe, Mode: 0755, Size: int64(len(content)), Typeflag: tar.TypeReg})
	_, _ = tw.Write(content)
	_ = tw.Close()
	_ = gz.Close()
	return name + "-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz", buf.Bytes()
}

// add records a probed host once something is installed from it; github.com is never recorded
func TestRunAdd_RecordsAProbedHostOnceInstalled(t *testing.T) {
	e := newSourcesEnv(t)
	serveFakeMallet(t)
	probe := fakegh.NewProbe()
	probe.GHE("ghe2.example.com", "org/tool")
	old := provider.ProbeClient
	provider.ProbeClient = probe.Client()
	t.Cleanup(func() { provider.ProbeClient = old })

	file, body := toolArchive(t, "tool")
	e.gh.Host("ghe2.example.com").AddRelease("org/tool", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: file, Body: body}}})
	otherFile, otherBody := toolArchive(t, "other")
	e.gh.AddRelease("org/other", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: otherFile, Body: otherBody}}})
	setYes(true)
	t.Cleanup(func() { setYes(false) })
	ui.SetInput(strings.NewReader(strings.Repeat("\n", 20)))

	if err := runAdd(cmdWithContext(), []string{"ghe2.example.com/org/tool"}); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	m, err := config.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if m.Sources["tool"] != "ghe2.example.com/org/tool" {
		t.Fatalf("sources %v\n%s", m.Sources, e.out.String())
	}
	if m.Hosts["ghe2.example.com"].Provider != provider.GitHub {
		t.Errorf("the probed host is recorded: %v", m.Hosts)
	}

	if err := runAdd(cmdWithContext(), []string{"org/other"}); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	m, _ = config.LoadManifest()
	if m.Sources["other"] != "github.com/org/other" || len(m.Hosts) != 2 {
		t.Errorf("%v %v\n%s", m.Sources, m.Hosts, e.out.String())
	}
}
