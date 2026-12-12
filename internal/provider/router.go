package provider

import (
	"context"
	"fmt"
	"sync"

	"github.com/meop/gitbin/internal/config"
)

// Router is the Provider the commands use: it sends each call to the provider its source's host speaks.
type Router struct {
	Hosts *Hosts
	// Impl is the provider for each provider name.
	Impl map[string]Provider
}

// NewRouter routes through hosts to impl.
func NewRouter(hosts *Hosts, impl map[string]Provider) *Router {
	return &Router{Hosts: hosts, Impl: impl}
}

// For is the provider source's host speaks.
func (r *Router) For(ctx context.Context, source string) (Provider, error) {
	host, path, err := SplitSource(source)
	if err != nil {
		return nil, err
	}
	return r.ForHost(ctx, host, path)
}

// ForHost is the provider host speaks, probing it for the project at path when it is not known.
func (r *Router) ForHost(ctx context.Context, host, path string) (Provider, error) {
	name, err := r.Hosts.Provider(ctx, host, path)
	if err != nil {
		return nil, err
	}
	p, ok := r.Impl[name]
	if !ok {
		return nil, fmt.Errorf("%s: no %s provider", host, name)
	}
	return p, nil
}

func (r *Router) GetLatestRelease(ctx context.Context, source string, spec Spec) (Release, error) {
	p, err := r.For(ctx, source)
	if err != nil {
		return Release{}, err
	}
	return p.GetLatestRelease(ctx, source, spec)
}

func (r *Router) GetReleaseByTag(ctx context.Context, source, tag string) (Release, error) {
	p, err := r.For(ctx, source)
	if err != nil {
		return Release{}, err
	}
	return p.GetReleaseByTag(ctx, source, tag)
}

func (r *Router) FindLatestMatching(ctx context.Context, source string, c config.Constraint, spec Spec) (Release, error) {
	p, err := r.For(ctx, source)
	if err != nil {
		return Release{}, err
	}
	return p.FindLatestMatching(ctx, source, c, spec)
}

func (r *Router) DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error {
	p, err := r.For(ctx, source)
	if err != nil {
		return err
	}
	return p.DownloadAsset(ctx, source, tag, pattern, dest)
}

func (r *Router) Checksums(ctx context.Context, source string, rel Release, assets []Asset) (map[string]string, error) {
	p, err := r.For(ctx, source)
	if err != nil {
		return nil, err
	}
	return p.Checksums(ctx, source, rel, assets)
}

// Login is the login tok belongs to on host, and the provider's name. A host not yet known is asked for the token's
// user, which tells the provider too.
func (r *Router) Login(ctx context.Context, host, tok string) (prov, login string, err error) {
	if err := ValidHost(host); err != nil {
		return "", "", err
	}
	if err := r.Hosts.Conflict(host); err != nil {
		return "", "", err
	}
	if prov, ok := r.Hosts.Known(host); ok {
		return r.userOn(ctx, prov, host, tok)
	}
	prov, login, err = ProbeUser(ctx, ProbeClient, host, tok)
	if err != nil {
		return "", "", err
	}
	r.Hosts.Found(host, prov)
	return prov, login, nil
}

// User is the login tok belongs to on host.
func (r *Router) User(ctx context.Context, host, tok string) (string, error) {
	_, login, err := r.Login(ctx, host, tok)
	return login, err
}

func (r *Router) userOn(ctx context.Context, prov, host, tok string) (string, string, error) {
	p, ok := r.Impl[prov]
	if !ok {
		return "", "", fmt.Errorf("%s: no %s provider", host, prov)
	}
	login, err := p.User(ctx, host, tok)
	return prov, login, err
}

// BatchLatestVersions hands each provider its hosts' items in one batch, and returns results in the order of items. An
// item whose host no provider answers for carries that as its error.
func (r *Router) BatchLatestVersions(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult {
	results := make([]BatchResult, len(items))
	groups := map[Provider][]int{}
	var order []Provider
	for i, item := range items {
		p, err := r.For(ctx, item.Source)
		if err != nil {
			results[i] = BatchResult{Key: item.Key, Err: err}
			continue
		}
		if _, ok := groups[p]; !ok {
			order = append(order, p)
		}
		groups[p] = append(groups[p], i)
	}
	var wg sync.WaitGroup
	for _, p := range order {
		idx := groups[p]
		wg.Go(func() {
			sub := make([]BatchItem, len(idx))
			for j, i := range idx {
				sub[j] = items[i]
			}
			for j, res := range p.BatchLatestVersions(ctx, sub, cacheTTL) {
				results[idx[j]] = res
			}
		})
	}
	wg.Wait()
	return results
}
