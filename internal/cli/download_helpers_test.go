package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/golie/ui"
)

// fakeGHClient is an in-process provider.Provider.
type fakeGHClient struct {
	mu         sync.Mutex
	downloaded []string
	failAssets map[string]bool

	latestRelease    provider.Release
	latestReleaseErr error
	tagRelease       provider.Release
	tagReleaseErr    error
	// downloadContent makes DownloadAsset write real bytes, for callers that extract what was downloaded.
	downloadContent []byte
}

func (f *fakeGHClient) GetLatestRelease(context.Context, string, provider.Spec) (provider.Release, error) {
	return f.latestRelease, f.latestReleaseErr
}
func (f *fakeGHClient) GetReleaseByTag(context.Context, string, string) (provider.Release, error) {
	return f.tagRelease, f.tagReleaseErr
}
func (f *fakeGHClient) FindLatestMatching(context.Context, string, config.Constraint, provider.Spec) (provider.Release, error) {
	return provider.Release{}, nil
}
func (f *fakeGHClient) Checksums(context.Context, string, provider.Release, []provider.Asset) (map[string]string, error) {
	return nil, nil
}
func (f *fakeGHClient) User(context.Context, string, string) (string, error) { return "", nil }
func (f *fakeGHClient) DownloadAsset(_ context.Context, _, _, pattern, dest string) error {
	f.mu.Lock()
	f.downloaded = append(f.downloaded, pattern)
	fail := f.failAssets[pattern]
	content := f.downloadContent
	f.mu.Unlock()
	if fail {
		return fmt.Errorf("simulated failure for %s", pattern)
	}
	if content != nil {
		if err := os.MkdirAll(dest, 0755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dest, pattern), content, 0644)
	}
	return nil
}
func (f *fakeGHClient) BatchLatestVersions(context.Context, []provider.BatchItem, string) []provider.BatchResult {
	return nil
}

func TestDownloadAllAssets_FlattensAcrossPackages(t *testing.T) {
	client := &fakeGHClient{}
	downloads := []assetDownload{
		{pkgIdx: 0, source: "github.com/o/r1", tagName: "v1", cacheDir: t.TempDir(), displayName: "pkg1", asset: provider.Asset{Name: "a1"}},
		{pkgIdx: 0, source: "github.com/o/r1", tagName: "v1", cacheDir: t.TempDir(), displayName: "pkg1", asset: provider.Asset{Name: "a2"}},
		{pkgIdx: 1, source: "github.com/o/r2", tagName: "v1", cacheDir: t.TempDir(), displayName: "pkg2", asset: provider.Asset{Name: "b1"}},
	}

	errs := downloadAllAssets(context.Background(), client, downloads, 5)
	if len(errs) != 0 {
		t.Fatalf("expected no errors, got %v", errs)
	}
	if len(client.downloaded) != 3 {
		t.Fatalf("expected all 3 assets across both packages to be attempted in one flat pool, got %d: %v", len(client.downloaded), client.downloaded)
	}
}

func TestDownloadAllAssets_SkipsAlreadyCached(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cached.tar.gz"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	client := &fakeGHClient{}
	downloads := []assetDownload{
		{pkgIdx: 0, source: "github.com/o/r", tagName: "v1", cacheDir: dir, displayName: "pkg", asset: provider.Asset{Name: "cached.tar.gz"}},
	}

	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })

	errs := downloadAllAssets(context.Background(), client, downloads, 5)
	if len(errs) != 0 {
		t.Fatalf("expected no errors, got %v", errs)
	}
	if len(client.downloaded) != 0 {
		t.Errorf("expected the already-cached asset to be skipped, but DownloadAsset was called: %v", client.downloaded)
	}

	if out := buf.String(); out != "" {
		t.Errorf("expected no output for an already-cached asset (no report line, no fetch line), got:\n%s", out)
	}
}

// The download block asks for a blank line after it only when it printed something and something follows.
func TestDownloadAllAssets_RunsTightIntoTheWorkAfterIt(t *testing.T) {
	t.Run("real download, then more output", func(t *testing.T) {
		var buf bytes.Buffer
		ui.SetOutput(&buf)
		t.Cleanup(func() { ui.SetOutput(os.Stdout) })

		client := &fakeGHClient{}
		downloads := []assetDownload{
			{pkgIdx: 0, source: "github.com/o/r", tagName: "v1", cacheDir: t.TempDir(), displayName: "pkg", asset: provider.Asset{Name: "a1"}},
		}
		if errs := downloadAllAssets(context.Background(), client, downloads, 5); len(errs) != 0 {
			t.Fatalf("expected no errors, got %v", errs)
		}
		ui.Out("next section")

		want := "pkg: asset fetching [a1]...\nnext section\n"
		if got := buf.String(); got != want {
			t.Errorf("got %q, want %q (the downloads are part of the work after them: no blank between)", got, want)
		}
	})

	t.Run("cached-only, then more output", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "cached.tar.gz"), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		ui.SetOutput(&buf)
		t.Cleanup(func() { ui.SetOutput(os.Stdout) })

		client := &fakeGHClient{}
		downloads := []assetDownload{
			{pkgIdx: 0, source: "github.com/o/r", tagName: "v1", cacheDir: dir, displayName: "pkg", asset: provider.Asset{Name: "cached.tar.gz"}},
		}
		if errs := downloadAllAssets(context.Background(), client, downloads, 5); len(errs) != 0 {
			t.Fatalf("expected no errors, got %v", errs)
		}
		ui.Out("next section")

		want := "next section\n"
		if got := buf.String(); got != want {
			t.Errorf("got %q, want %q (a fully-cached, silent download block must not manufacture a leading blank line)", got, want)
		}
	})

	t.Run("nothing follows, no trailing blank", func(t *testing.T) {
		var buf bytes.Buffer
		ui.SetOutput(&buf)
		t.Cleanup(func() { ui.SetOutput(os.Stdout) })

		client := &fakeGHClient{}
		downloads := []assetDownload{
			{pkgIdx: 0, source: "github.com/o/r", tagName: "v1", cacheDir: t.TempDir(), displayName: "pkg", asset: provider.Asset{Name: "a1"}},
		}
		if errs := downloadAllAssets(context.Background(), client, downloads, 5); len(errs) != 0 {
			t.Fatalf("expected no errors, got %v", errs)
		}

		want := "pkg: asset fetching [a1]...\n"
		if got := buf.String(); got != want {
			t.Errorf("got %q, want %q (no trailing blank when the download block is the last output)", got, want)
		}
	})
}

func TestDownloadAllAssets_ErrorsMapToOwningPackage(t *testing.T) {
	client := &fakeGHClient{failAssets: map[string]bool{"bad1": true, "bad2": true}}
	downloads := []assetDownload{
		{pkgIdx: 0, source: "github.com/o/r", tagName: "v1", cacheDir: t.TempDir(), displayName: "pkg0", asset: provider.Asset{Name: "bad1"}},
		{pkgIdx: 0, source: "github.com/o/r", tagName: "v1", cacheDir: t.TempDir(), displayName: "pkg0", asset: provider.Asset{Name: "bad2"}},
		{pkgIdx: 1, source: "github.com/o/r", tagName: "v1", cacheDir: t.TempDir(), displayName: "pkg1", asset: provider.Asset{Name: "ok"}},
	}

	errs := downloadAllAssets(context.Background(), client, downloads, 5)
	if len(errs) != 1 {
		t.Fatalf("expected exactly one failed package, got %d: %v", len(errs), errs)
	}
	if _, ok := errs[0]; !ok {
		t.Errorf("expected pkgIdx 0 to have an error, got %v", errs)
	}
	if err, ok := errs[1]; ok {
		t.Errorf("pkgIdx 1 should have no error, got %v", err)
	}
	if !strings.Contains(errs[0].Error(), "bad1") {
		t.Errorf("expected the first failing asset (bad1, by input order) to be the representative error, got: %v", errs[0])
	}
}
