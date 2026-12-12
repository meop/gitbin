package provider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ResolvePointer follows the spec's pointer asset, whose content is a tag of the same project. rel keeps its TagName;
// only its Assets are replaced, and AssetTag records the tag they hang off, which downloads name. The pointed-at
// release is not itself followed. A release without the pointer asset is returned as it is.
func ResolvePointer(ctx context.Context, p Provider, source string, rel Release, spec Spec) (Release, error) {
	pointer := spec.Pointer
	if pointer == "" || !slices.ContainsFunc(rel.Assets, func(a Asset) bool { return a.Name == pointer }) {
		return rel, nil
	}

	tmp, err := os.MkdirTemp("", "gitbin-pointer-*")
	if err != nil {
		return Release{}, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := p.DownloadAsset(ctx, source, rel.DownloadTag(), pointer, tmp); err != nil {
		return Release{}, fmt.Errorf("release %s: fetching %s: %w", rel.TagName, pointer, err)
	}
	body, err := os.ReadFile(filepath.Join(tmp, pointer))
	if err != nil {
		return Release{}, fmt.Errorf("release %s: reading %s: %w", rel.TagName, pointer, err)
	}
	tag := strings.TrimSpace(string(body))
	if tag == "" {
		return Release{}, fmt.Errorf("release %s: %s was empty", rel.TagName, pointer)
	}

	hopped, err := p.GetReleaseByTag(ctx, source, tag)
	if err != nil {
		return Release{}, fmt.Errorf("release %s points at %q, which could not be fetched: %w", rel.TagName, tag, err)
	}
	hopped.AssetTag = hopped.TagName
	hopped.TagName = rel.TagName
	return hopped, nil
}
