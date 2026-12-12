package gh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/meop/gitbin/internal/ghapi"
	"github.com/meop/gitbin/internal/httpc"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
)

const batchSize = 50

type graphQLResponse struct {
	Data   map[string]json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// GitHub answers 200 for a batch even when some aliased queries failed; those errors sit beside the rest's data.
func (resp graphQLResponse) errorMessages() string {
	msgs := make([]string, 0, len(resp.Errors))
	for _, e := range resp.Errors {
		if e.Message != "" {
			msgs = append(msgs, e.Message)
		}
	}
	return strings.Join(msgs, "; ")
}

type releaseField struct {
	LatestRelease *struct {
		TagName string `json:"tagName"`
	} `json:"latestRelease"`
	// Refs are the tags of the pin's line under the spec's first form, BareRefs under its second
	Refs     *refNodes `json:"tagRefs"`
	BareRefs *refNodes `json:"bareTagRefs"`
}

type refNodes struct {
	Nodes []struct {
		Name string `json:"name"`
	} `json:"nodes"`
}

func (n *refNodes) names() []string {
	if n == nil {
		return nil
	}
	tags := make([]string, len(n.Nodes))
	for i, node := range n.Nodes {
		tags[i] = node.Name
	}
	return tags
}

const restWorkers = 5

// BatchLatestVersions finds each item's latest tag. github.com items with a token go in GraphQL batches; the rest are
// REST lookups through a bounded pool.
func BatchLatestVersions(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult {
	results := make([]BatchResult, len(items))
	token, _ := ghapi.Token(ghapi.Host)
	var graphQL, rest []int
	for i, item := range items {
		r, err := parseSource(item.Source)
		if err != nil {
			results[i] = BatchResult{Key: item.Key, Err: err}
			continue
		}
		if r.host == ghapi.Host && token != "" {
			graphQL = append(graphQL, i)
		} else {
			rest = append(rest, i)
		}
	}

	for start := 0; start < len(graphQL); start += batchSize {
		idx := graphQL[start:min(start+batchSize, len(graphQL))]
		sub := make([]BatchItem, len(idx))
		for j, i := range idx {
			sub[j] = items[i]
		}
		for j, r := range executeBatch(ctx, sub, cacheTTL) {
			results[idx[j]] = r
		}
	}

	if ttl, err := time.ParseDuration(cacheTTL); err == nil && ttl > 0 {
		ctx = httpc.WithTTL(ctx, ttl)
	}
	tasks := make([]parallel.Task[BatchResult], len(rest))
	for j, i := range rest {
		tasks[j] = parallel.Task[BatchResult]{
			Name: items[i].Key,
			Run:  func() (BatchResult, error) { return restLatest(ctx, items[i]), nil },
		}
	}
	for j, res := range parallel.Run(ctx, tasks, restWorkers) {
		r := res.Value
		if res.Err != nil {
			r = BatchResult{Key: items[rest[j]].Key, Err: res.Err}
		}
		results[rest[j]] = r
	}
	return results
}

func restLatest(ctx context.Context, item BatchItem) BatchResult {
	r, err := parseSource(item.Source)
	if err != nil {
		return BatchResult{Key: item.Key, Err: err}
	}
	if item.Pin.Raw == "" {
		tag, err := provider.LatestTag(ctx, item.Source, item.Spec, finder{r})
		return BatchResult{Key: item.Key, LatestTag: tag, Err: err}
	}
	tag, err := pinnedTag(ctx, r, item)
	return BatchResult{Key: item.Key, LatestTag: tag, Err: err}
}

func pinnedTag(ctx context.Context, r repoRef, item BatchItem) (string, error) {
	return provider.PinnedTag(ctx, item.Source, item.Spec, item.Pin, finder{r})
}

func executeBatch(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult {
	results := make([]BatchResult, len(items))

	aliases := make([]string, len(items))
	ownerMap := make(map[string][2]string)

	for i, item := range items {
		r, err := parseSource(item.Source)
		if err != nil {
			results[i] = BatchResult{Key: item.Key, Err: err}
			continue
		}
		alias := fmt.Sprintf("r%d", i)
		aliases[i] = alias
		ownerMap[alias] = [2]string{r.owner, r.repo}
	}

	query := buildBatchQuery(items, aliases, ownerMap)

	ttl, _ := time.ParseDuration(cacheTTL)
	out, err := ghapi.GraphQL(ctx, query, ttl)
	if err != nil {
		for i := range items {
			if results[i].Err != nil {
				continue
			}
			results[i] = BatchResult{Key: items[i].Key, Err: err}
		}
		return results
	}

	var resp graphQLResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		for i := range items {
			if results[i].Err != nil {
				continue
			}
			results[i] = BatchResult{Key: items[i].Key, Err: fmt.Errorf("parsing batch response: %w", err)}
		}
		return results
	}

	for i, item := range items {
		if results[i].Err != nil {
			continue
		}
		alias := aliases[i]
		raw, ok := resp.Data[alias]
		if !ok {
			if msg := resp.errorMessages(); msg != "" {
				results[i] = BatchResult{Key: item.Key, Err: fmt.Errorf("%s", msg)}
			} else {
				results[i] = BatchResult{Key: item.Key, Err: fmt.Errorf("no data for %s in batch response", item.Key)}
			}
			continue
		}
		var rf releaseField
		if err := json.Unmarshal(raw, &rf); err != nil {
			results[i] = BatchResult{Key: item.Key, Err: fmt.Errorf("parsing release data for %s: %w", item.Key, err)}
			continue
		}

		tag, err := extractTag(rf, item)
		if errors.Is(err, errNeedTags) {
			tag, err = tagsLatest(ctx, item, rf.LatestRelease.TagName)
		}
		if err != nil {
			results[i] = BatchResult{Key: item.Key, Err: err}
			continue
		}
		results[i] = BatchResult{Key: item.Key, LatestTag: tag}
	}

	return results
}

func buildBatchQuery(items []BatchItem, aliases []string, ownerMap map[string][2]string) string {
	var b strings.Builder
	b.WriteString("{\n")
	for i, item := range items {
		if aliases[i] == "" {
			continue
		}
		pair := ownerMap[aliases[i]]
		fmt.Fprintf(&b, "  %s: repository(owner: %q, name: %q) {\n", aliases[i], pair[0], pair[1])
		if item.Pin.Raw != "" {
			for j, form := range item.Spec.Forms() {
				alias := [...]string{"tagRefs", "bareTagRefs"}[j]
				fmt.Fprintf(&b, "    %s: refs(refPrefix: \"refs/tags/\", query: %q, orderBy: {field: TAG_COMMIT_DATE, direction: DESC}, first: 100) { nodes { name } }\n", alias, provider.LinePrefix(form.Tag, item.Pin))
			}
		} else {
			b.WriteString("    latestRelease { tagName }\n")
		}
		b.WriteString("  }\n")
	}
	b.WriteString("}")
	return b.String()
}

var errNeedTags = errors.New("latest release is not one of the template's tags")

// GitHub takes a refPrefix only as a whole ref namespace, so the prefix goes in the name query and the answer is
// filtered here.
func extractTag(rf releaseField, item BatchItem) (string, error) {
	if item.Pin.Raw == "" {
		if rf.LatestRelease == nil {
			return "", fmt.Errorf("no latest release returned")
		}
		if !provider.Usable(rf.LatestRelease.TagName, item.Spec) {
			return "", errNeedTags
		}
		return rf.LatestRelease.TagName, nil
	}
	for i, form := range item.Spec.Forms() {
		refs := rf.Refs
		if i == 1 {
			refs = rf.BareRefs
		}
		if tag, ok := provider.NewestTag(refs.names(), form, item.Pin); ok {
			return tag, nil
		}
	}
	return "", fmt.Errorf("%s: %w matching %q", item.Source, provider.ErrNoMatch, item.Pin.Raw)
}

func tagsLatest(ctx context.Context, item BatchItem, latest string) (string, error) {
	r, err := parseSource(item.Source)
	if err != nil {
		return "", err
	}
	return provider.LatestTagByTags(ctx, item.Source, item.Spec, finder{r}, latest)
}
