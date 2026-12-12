package gh

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/provider"
)

func TestBuildBatchQuery_Floating(t *testing.T) {
	items := []BatchItem{
		{Key: "fzf", Source: "github.com/junegunn/fzf"},
		{Key: "gh", Source: "github.com/cli/cli"},
	}
	aliases := []string{"r0", "r1"}
	ownerMap := map[string][2]string{
		"r0": {"junegunn", "fzf"},
		"r1": {"cli", "cli"},
	}

	query := buildBatchQuery(items, aliases, ownerMap)

	if !strings.Contains(query, "latestRelease") {
		t.Error("expected latestRelease for floating packages")
	}
	if strings.Contains(query, "refs(") {
		t.Error("should not request refs for floating packages")
	}
	if !strings.Contains(query, `owner: "junegunn"`) {
		t.Error("expected junegunn owner in query")
	}
	if !strings.Contains(query, `name: "cli"`) {
		t.Error("expected cli repo name in query")
	}
}

func TestBuildBatchQuery_Pinned(t *testing.T) {
	c, _ := config.ParseConstraint("14")
	items := []BatchItem{
		{Key: "rg@14", Source: "github.com/BurntSushi/ripgrep", Pin: c},
	}
	aliases := []string{"r0"}
	ownerMap := map[string][2]string{
		"r0": {"BurntSushi", "ripgrep"},
	}

	query := buildBatchQuery(items, aliases, ownerMap)

	if !strings.Contains(query, `refPrefix: "refs/tags/", query: "v14",`) {
		t.Error("expected the v form's prefix and the major, with no dot, in the refs query")
	}
	if !strings.Contains(query, `refPrefix: "refs/tags/", query: "14",`) {
		t.Error("expected the bare form's major in the refs query")
	}
	if strings.Count(query, "refs(") != 2 {
		t.Errorf("the default is two refs queries, a v-prefixed and a bare one: %s", query)
	}
	if strings.Contains(query, "latestRelease") {
		t.Error("a pin reads no latest release: the template says which tags are its own")
	}
}

func TestBuildBatchQuery_PinnedExplicitTemplateIsOneQuery(t *testing.T) {
	c, _ := config.ParseConstraint("14")
	items := []BatchItem{{Key: "rg@14", Source: "github.com/BurntSushi/ripgrep", Pin: c, Spec: provider.Spec{Tag: "{version}"}}}
	query := buildBatchQuery(items, []string{"r0"}, map[string][2]string{"r0": {"BurntSushi", "ripgrep"}})
	if strings.Count(query, "refs(") != 1 || !strings.Contains(query, `query: "14",`) {
		t.Errorf("an explicit template asks once: %s", query)
	}
}

func TestBuildBatchQuery_PinnedMinor(t *testing.T) {
	c, _ := config.ParseConstraint("0.70")
	items := []BatchItem{
		{Key: "fzf@0.70", Source: "github.com/junegunn/fzf", Pin: c},
		{Key: "jq@1.7", Source: "github.com/jqlang/jq", Pin: config.Constraint{Level: config.PinMinor, Major: 1, Minor: 7, Raw: "1.7"}, Spec: provider.Spec{Tag: "jq-{version}"}},
		{Key: "biome@2", Source: "github.com/biomejs/biome", Pin: config.Constraint{Level: config.PinMajor, Major: 2, Minor: -1, Raw: "2"}, Spec: provider.Spec{Tag: "@biomejs/biome@{version}"}},
	}
	aliases := []string{"r0", "r1", "r2"}
	ownerMap := map[string][2]string{
		"r0": {"junegunn", "fzf"},
		"r1": {"jqlang", "jq"},
		"r2": {"biomejs", "biome"},
	}

	query := buildBatchQuery(items, aliases, ownerMap)

	for _, want := range []string{`query: "v0.70",`, `query: "0.70",`, `query: "jq-1.7",`, `query: "@biomejs/biome@2",`} {
		if !strings.Contains(query, want) {
			t.Errorf("expected %s in %s", want, query)
		}
	}
}

func TestBuildBatchQuery_Mixed(t *testing.T) {
	c, _ := config.ParseConstraint("0.70")
	items := []BatchItem{
		{Key: "fzf", Source: "github.com/junegunn/fzf"},
		{Key: "fzf@0.70", Source: "github.com/junegunn/fzf", Pin: c},
	}
	aliases := []string{"r0", "r1"}
	ownerMap := map[string][2]string{
		"r0": {"junegunn", "fzf"},
		"r1": {"junegunn", "fzf"},
	}

	query := buildBatchQuery(items, aliases, ownerMap)

	if !strings.Contains(query, "r0: repository") {
		t.Error("expected r0 alias")
	}
	if !strings.Contains(query, "r1: repository") {
		t.Error("expected r1 alias")
	}
}

func item(pin, tmpl string) BatchItem {
	it := BatchItem{Key: "k", Source: "github.com/o/r", Spec: provider.Spec{Tag: config.TagTemplate(tmpl)}}
	if pin != "" {
		it.Pin, _ = config.ParseConstraint(pin)
	}
	return it
}

func refsOf(t *testing.T, raw string) releaseField {
	t.Helper()
	var rf releaseField
	if err := json.Unmarshal([]byte(raw), &rf); err != nil {
		t.Fatal(err)
	}
	return rf
}

func TestExtractTag_Floating(t *testing.T) {
	tag, err := extractTag(refsOf(t, `{"latestRelease":{"tagName":"v1.2.3"}}`), item("", ""))
	if err != nil || tag != "v1.2.3" {
		t.Errorf("got %q, %v, want v1.2.3", tag, err)
	}
}

func TestExtractTag_FloatingBareIsTheDefaults(t *testing.T) {
	tag, err := extractTag(refsOf(t, `{"latestRelease":{"tagName":"16.0.0"}}`), item("", ""))
	if err != nil || tag != "16.0.0" {
		t.Errorf("%q, %v", tag, err)
	}
}

func TestExtractTag_PinPrefersTheVForm(t *testing.T) {
	both := `{"tagRefs":{"nodes":[{"name":"v14"},{"name":"v14.2.0"},{"name":"v140.0.0"}]},"bareTagRefs":{"nodes":[{"name":"14.9.0"}]}}`
	if tag, err := extractTag(refsOf(t, both), item("14", "")); err != nil || tag != "v14.2.0" {
		t.Errorf("%q, %v", tag, err)
	}
	onlyV := `{"tagRefs":{"nodes":[{"name":"v14"},{"name":"v140.0.0"}]},"bareTagRefs":{"nodes":[]}}`
	if tag, err := extractTag(refsOf(t, onlyV), item("14", "")); err != nil || tag != "v14" {
		t.Errorf("a major-only tag is in its line: %q, %v", tag, err)
	}
	bare := `{"tagRefs":{"nodes":[]},"bareTagRefs":{"nodes":[{"name":"14.1"},{"name":"14.3.0"},{"name":"140.0.0"}]}}`
	if tag, err := extractTag(refsOf(t, bare), item("14", "")); err != nil || tag != "14.3.0" {
		t.Errorf("no v tag falls to the bare form: %q, %v", tag, err)
	}
	if _, err := extractTag(refsOf(t, `{"tagRefs":{"nodes":[]},"bareTagRefs":{"nodes":[]}}`), item("14", "")); !errors.Is(err, provider.ErrNoMatch) {
		t.Errorf("%v", err)
	}
}

func TestExtractTag_FloatingOfAnotherTemplateNeedsTags(t *testing.T) {
	if _, err := extractTag(refsOf(t, `{"latestRelease":{"tagName":"nightly"}}`), item("", "")); !errors.Is(err, errNeedTags) {
		t.Errorf("a latest that is not one of the template's: %v", err)
	}
	if _, err := extractTag(refsOf(t, `{"latestRelease":{"tagName":"16.0.0"}}`), item("", "v{version}")); !errors.Is(err, errNeedTags) {
		t.Errorf("a bare latest is not an explicit v template's: %v", err)
	}
	if _, err := extractTag(refsOf(t, `{"latestRelease":{"tagName":"v2.0.0-rc.1"}}`), item("", "")); !errors.Is(err, errNeedTags) {
		t.Errorf("a latest that names a prerelease: %v", err)
	}
	tag, err := extractTag(refsOf(t, `{"latestRelease":{"tagName":"16.0.0"}}`), item("", "{version}"))
	if err != nil || tag != "16.0.0" {
		t.Errorf("%q, %v", tag, err)
	}
}

func TestExtractTag_Pinned(t *testing.T) {
	rf := refsOf(t, `{"tagRefs":{"nodes":[{"name":"v1.3.0"},{"name":"v1.2.0"},{"name":"v1.1.0"}]}}`)
	tag, err := extractTag(rf, item("1", ""))
	if err != nil || tag != "v1.3.0" {
		t.Errorf("got %q, %v, want v1.3.0 (highest matching v1.x)", tag, err)
	}
}

func TestExtractTag_PinnedSkipsPrerelease(t *testing.T) {
	rf := refsOf(t, `{"tagRefs":{"nodes":[{"name":"v1.4.0-rc.1"},{"name":"v1.3.0"},{"name":"v1.2.0"}]}}`)
	tag, err := extractTag(rf, item("1", ""))
	if err != nil || tag != "v1.3.0" {
		t.Errorf("got %q, %v, want v1.3.0 (skipping rc pre-release)", tag, err)
	}
}

func TestExtractTag_PinnedTakesOnlyTheTemplatesTags(t *testing.T) {
	rf := refsOf(t, `{"tagRefs":{"nodes":[{"name":"v3.18.0"},{"name":"zcode-cli-v3.17.2"},{"name":"v3.17.2"},{"name":"zcode-cli-v3.18.0-alpha.1"}]}}`)
	tag, err := extractTag(rf, item("3", "zcode-cli-v{version}"))
	if err != nil || tag != "zcode-cli-v3.17.2" {
		t.Errorf("got %q, %v, want zcode-cli-v3.17.2", tag, err)
	}
	tag, err = extractTag(rf, item("3", ""))
	if err != nil || tag != "v3.18.0" {
		t.Errorf("got %q, %v, want v3.18.0", tag, err)
	}
	rf = refsOf(t, `{"tagRefs":{"nodes":[{"name":"1.3.0"},{"name":"1.2.0"}]}}`)
	if _, err := extractTag(rf, item("1", "")); err == nil {
		t.Error("a bare tag is not of the default template")
	}
	if tag, err := extractTag(rf, item("1", "{version}")); err != nil || tag != "1.3.0" {
		t.Errorf("%q, %v", tag, err)
	}
}

func TestExtractTag_PinnedNoMatch(t *testing.T) {
	rf := refsOf(t, `{"tagRefs":{"nodes":[{"name":"v1.0.0"}]}}`)
	_, err := extractTag(rf, item("99", ""))
	if !errors.Is(err, provider.ErrNoMatch) {
		t.Errorf("expected no-match when no matching release: %v", err)
	}
}

func TestExtractTag_NoLatestRelease(t *testing.T) {
	_, err := extractTag(releaseField{}, item("", ""))
	if err == nil {
		t.Error("expected error when no latest release")
	}
}

// a repo whose latest release is another's gets its newest tag of the template by a tag query
func TestBatch_GraphQLLatestThatIsNotTheTemplatesAsksTheTags(t *testing.T) {
	s := fakeAPI(t)
	s.GraphQL = func(string) (int, string) {
		return 200, `{"data":{"r0":{"latestRelease":{"tagName":"dua-core-v3.3.0"}},"r1":{"latestRelease":{"tagName":"rel-16.0.0"}}}}`
	}
	s.AddRelease("o/dua", fakegh.Release{Tag: "v2.43.0"})
	s.AddRelease("o/dua", fakegh.Release{Tag: "v2.9.0"})
	s.AddRelease("o/dua", fakegh.Release{Tag: "dua-core-v3.3.0"})
	s.AddRelease("o/plain", fakegh.Release{Tag: "rel-16.0.0"})
	res := BatchLatestVersions(context.Background(), []BatchItem{
		{Key: "dua", Source: "github.com/o/dua"},
		{Key: "plain", Source: "github.com/o/plain"},
	}, "")
	if res[0].Err != nil || res[0].LatestTag != "v2.43.0" {
		t.Errorf("%+v", res[0])
	}
	if res[1].Err == nil || !strings.Contains(res[1].Err.Error(), `tag = "rel-{version}"`) || !strings.Contains(res[1].Err.Error(), `"v{version}" or "{version}"`) {
		t.Errorf("the tags that fit nothing say what entry would: %+v", res[1])
	}
}

func TestExecuteBatch_InvalidSourceSkipped(t *testing.T) {
	fakeGraphQL(t, 200, `{"data":{"r0":{"latestRelease":{"tagName":"v1.0.0"}}}}`)

	items := []BatchItem{
		{Key: "bad", Source: "not-a-valid-source"},
		{Key: "good", Source: "github.com/owner/repo"},
	}
	results := BatchLatestVersions(context.Background(), items, "")

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Err == nil {
		t.Error("expected error for invalid source")
	}
	if results[1].Err != nil {
		t.Errorf("expected no error for valid item, got %v", results[1].Err)
	}
	if results[1].LatestTag != "v1.0.0" {
		t.Errorf("got tag %q, want v1.0.0", results[1].LatestTag)
	}
}

// A request that fails outright is every item's error.
func TestExecuteBatch_CommandFailure(t *testing.T) {
	fakeGraphQL(t, 502, "boom")

	items := []BatchItem{
		{Key: "one", Source: "github.com/owner/repo1"},
		{Key: "two", Source: "github.com/owner/repo2"},
	}
	results := BatchLatestVersions(context.Background(), items, "")

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	for i, r := range results {
		if r.Err == nil {
			t.Errorf("result[%d]: expected error, got nil", i)
		}
	}
}

func TestExecuteBatch_MalformedResponse(t *testing.T) {
	fakeGraphQL(t, 200, `not json`)

	items := []BatchItem{{Key: "fzf", Source: "github.com/owner/repo"}}
	results := BatchLatestVersions(context.Background(), items, "")

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err == nil {
		t.Fatal("expected a parse error")
	}
}

// No alias data and no top-level errors still reports each item.
func TestExecuteBatch_MissingDataNoErrors(t *testing.T) {
	fakeGraphQL(t, 200, `{"data":{}}`)

	items := []BatchItem{{Key: "fzf", Source: "github.com/owner/repo"}}
	results := BatchLatestVersions(context.Background(), items, "")

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err == nil || !strings.Contains(results[0].Err.Error(), "no data for") {
		t.Errorf("expected generic 'no data for' fallback, got: %v", results[0].Err)
	}
}

func TestBatchLatestVersions_SurfacesGraphQLError(t *testing.T) {
	fakeGraphQL(t, 200, `{"data":{},"errors":[{"message":"Could not resolve to a Repository with the name owner/repo."}]}`)

	items := []BatchItem{{Key: "fzf", Source: "github.com/owner/repo"}}
	results := BatchLatestVersions(context.Background(), items, "")

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(results[0].Err.Error(), "Could not resolve to a Repository") {
		t.Errorf("expected the real GraphQL error message surfaced, got: %v", results[0].Err)
	}
	if strings.Contains(results[0].Err.Error(), "no data for") {
		t.Errorf("expected the real error, not the generic fallback, got: %v", results[0].Err)
	}
}

// an Enterprise host's items are REST lookups whatever token there is; GraphQL is github.com's, with a token
func TestBatchLatestVersions_RESTForEnterpriseHostsAndGraphQLForGitHub(t *testing.T) {
	s := fakeAPI(t)
	s.GraphQL = func(string) (int, string) {
		return 200, `{"data":{"r0":{"latestRelease":{"tagName":"v9.0.0"}}}}`
	}
	ghe := s.Host("ghe.example.com")
	for _, tag := range []string{"v2.9.0", "v3.0.0", "v3.1.0"} {
		ghe.AddRelease("org/tool", fakegh.Release{Tag: tag})
	}
	pin, _ := config.ParseConstraint("3.0")
	items := []BatchItem{
		{Key: "ghe", Source: "ghe.example.com/org/tool"},
		{Key: "gh", Source: "github.com/o/r"},
		{Key: "ghe@3.0", Source: "ghe.example.com/org/tool", Pin: pin},
		{Key: "gone", Source: "ghe.example.com/org/gone"},
	}
	res := BatchLatestVersions(context.Background(), items, "")
	if res[0].Err != nil || res[0].LatestTag != "v3.1.0" {
		t.Errorf("ghe: %+v", res[0])
	}
	if res[1].Err != nil || res[1].LatestTag != "v9.0.0" {
		t.Errorf("github.com goes in the GraphQL batch, alone in it: %+v", res[1])
	}
	if res[2].Err != nil || res[2].LatestTag != "v3.0.0" {
		t.Errorf("a pin on an Enterprise host: %+v", res[2])
	}
	if res[3].Err == nil {
		t.Error("a missing project fails on its own")
	}
	if len(ghe.Auth) != 0 {
		t.Errorf("a token was sent to the Enterprise host: %v", ghe.Auth)
	}
}
