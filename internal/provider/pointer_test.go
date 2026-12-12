package provider_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/meop/gitbin/internal/provider"
)

var llamaSpec = provider.Spec{Pointer: "nightly-tag.txt"}

// pointered's stable release v1.1.0 has only nightly-tag.txt, naming the prerelease b12858, which has the binaries.
type pointered struct {
	stubProvider
	tag string
	got []string
}

func (p *pointered) GetLatestRelease(context.Context, string, provider.Spec) (provider.Release, error) {
	return provider.Release{TagName: "v1.1.0", Assets: []provider.Asset{{Name: "nightly-tag.txt"}}}, nil
}

func (p *pointered) GetReleaseByTag(_ context.Context, _, tag string) (provider.Release, error) {
	p.got = append(p.got, tag)
	switch tag {
	case "b12858":
		return provider.Release{TagName: tag, IsPrerelease: true, Assets: []provider.Asset{{Name: "llama-b12858-linux.tar.gz"}, {Name: "nightly-tag.txt"}}}, nil
	case "v1.1.0":
		return provider.Release{TagName: tag, Assets: []provider.Asset{{Name: "nightly-tag.txt"}}}, nil
	}
	return provider.Release{}, fmt.Errorf("%w: %s", provider.ErrNotFound, tag)
}

func (p *pointered) DownloadAsset(_ context.Context, _, tag, pattern, dest string) error {
	p.got = append(p.got, "download "+tag+" "+pattern)
	return os.WriteFile(filepath.Join(dest, pattern), []byte(p.tag+"\n"), 0644)
}

func TestResolvePointer_HopsToTheNamedTag(t *testing.T) {
	p := &pointered{tag: "b12858"}
	rel, err := provider.ReleaseFor(context.Background(), p, "github.com/ggml-org/llama.cpp", "", llamaSpec)
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v1.1.0" || rel.DownloadTag() != "b12858" || len(rel.Assets) != 2 || rel.Assets[0].Name != "llama-b12858-linux.tar.gz" {
		t.Errorf("the tag stays, the assets are the named release's: %+v", rel)
	}
	if want := []string{"download v1.1.0 nightly-tag.txt", "b12858"}; fmt.Sprint(p.got) != fmt.Sprint(want) {
		t.Errorf("calls %v, want %v", p.got, want)
	}
}

func TestResolvePointer_IsFollowedOnce(t *testing.T) {
	p := &pointered{tag: "b12858"}
	rel, err := provider.ResolvePointer(context.Background(), p, "github.com/o/r", provider.Release{TagName: "v1.1.0", Assets: []provider.Asset{{Name: "nightly-tag.txt"}}}, llamaSpec)
	if err != nil {
		t.Fatal(err)
	}
	if rel.DownloadTag() != "b12858" {
		t.Fatalf("%+v", rel)
	}
	downloads := 0
	for _, c := range p.got {
		if len(c) > 8 && c[:8] == "download" {
			downloads++
		}
	}
	if downloads != 1 {
		t.Errorf("the hopped release holds a nightly-tag.txt too, which is not followed: %v", p.got)
	}
}

func TestResolvePointer_OnlyTheEntrysPointerIsFollowed(t *testing.T) {
	p := &pointered{tag: "b12858"}
	rel, err := provider.ReleaseFor(context.Background(), p, "github.com/o/r", "", provider.Spec{})
	if err != nil || rel.DownloadTag() != "v1.1.0" || len(p.got) != 0 {
		t.Errorf("a package with no pointer is left alone: %+v, %v, %v", rel, err, p.got)
	}
	rel, err = provider.ReleaseFor(context.Background(), p, "github.com/o/r", "", provider.Spec{Pointer: "other.txt"})
	if err != nil || rel.DownloadTag() != "v1.1.0" || len(p.got) != 0 {
		t.Errorf("a pointer the release does not have follows nothing: %+v, %v, %v", rel, err, p.got)
	}
}

func TestResolvePointer_NoPointerPassesThrough(t *testing.T) {
	rel := provider.Release{TagName: "b1", Assets: []provider.Asset{{Name: "x.tar.gz"}}}
	got, err := provider.ResolvePointer(context.Background(), &pointered{}, "github.com/o/r", rel, llamaSpec)
	if err != nil || fmt.Sprint(got) != fmt.Sprint(rel) {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestResolvePointer_Failures(t *testing.T) {
	ctx := context.Background()
	if _, err := provider.ReleaseFor(ctx, &pointered{tag: ""}, "github.com/o/r", "", llamaSpec); err == nil {
		t.Error("an empty pointer file is an error")
	}
	if _, err := provider.ReleaseFor(ctx, &pointered{tag: "gone"}, "github.com/o/r", "", llamaSpec); err == nil {
		t.Error("a pointer to a tag with no release is an error")
	}
}

func TestReleaseAt_FollowsPointers(t *testing.T) {
	p := &pointered{tag: "b12858"}
	rel, err := provider.ReleaseAt(context.Background(), p, "gitlab.com/g/s/p", "v1.1.0", llamaSpec)
	if err != nil || rel.TagName != "v1.1.0" || rel.DownloadTag() != "b12858" {
		t.Errorf("%+v, %v", rel, err)
	}
}
