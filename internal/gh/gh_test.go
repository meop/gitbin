package gh

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/ghapi"
	"github.com/meop/gitbin/internal/provider"
)

func withTestHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("GITBIN_TEST_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	return tmp
}

func fakeAPI(t *testing.T) *fakegh.Server {
	t.Helper()
	withTestHome(t)
	return fakegh.New(t)
}

func fakeGraphQL(t *testing.T, code int, body string) {
	t.Helper()
	fakeAPI(t).GraphQL = func(string) (int, string) { return code, body }
}

// fakeReleases flags a tag with "-alpha" or "-rc" a prerelease.
func fakeReleases(t *testing.T, tags ...string) *fakegh.Server {
	t.Helper()
	s := fakeAPI(t)
	for _, tag := range slices.Backward(tags) {
		s.AddRelease("owner/repo", fakegh.Release{Tag: tag, Prerelease: strings.Contains(tag, "-alpha") || strings.Contains(tag, "-rc")})
	}
	return s
}

const src = "github.com/owner/repo"

func TestParseSource(t *testing.T) {
	cases := []struct {
		source  string
		want    repoRef
		wantErr bool
	}{
		{"github.com/junegunn/fzf", repoRef{"github.com", "junegunn", "fzf"}, false},
		{"ghe.example.com/myorg/mytool", repoRef{"ghe.example.com", "myorg", "mytool"}, false},
		{"github.com/vercel/next.js", repoRef{"github.com", "vercel", "next.js"}, false},
		{"github.com/", repoRef{}, true},
		{"notgithub", repoRef{}, true},
		{"github.com/onlyone", repoRef{}, true},
		{"github.com/a/b/c", repoRef{}, true},
	}
	for _, c := range cases {
		got, err := parseSource(c.source)
		if c.wantErr != (err != nil) || got != c.want {
			t.Errorf("parseSource(%q) = %+v, %v; want %+v, error %v", c.source, got, err, c.want, c.wantErr)
		}
	}
}

// with no token a public repo's releases are still read, and nothing is sent
func TestAnonymous_ReadsPublicReleases(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Open = true
	t.Setenv("GH_TOKEN", "")

	rel, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if err != nil || rel.TagName != "v1.0.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if len(s.Auth) != 0 {
		t.Errorf("an anonymous request carried %v", s.Auth)
	}
}

// the token goes out as a Bearer, and a token GitHub turns away is not retried or asked for again
func TestToken_BearerAndRefusedOnce(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	if _, err := GetLatestRelease(context.Background(), src, provider.Spec{}); err != nil {
		t.Fatal(err)
	}
	if len(s.Auth) != 1 || s.Auth[0] != "Bearer "+fakegh.Token {
		t.Errorf("sent %v", s.Auth)
	}
	t.Setenv("GH_TOKEN", "stale")
	_, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if !errors.Is(err, ghapi.ErrAuthFailed) || !strings.Contains(err.Error(), "gitbin auth login github.com") || !strings.Contains(err.Error(), "GH_TOKEN") {
		t.Fatalf("expected the auth error, saying how to log in: %v", err)
	}
	if n := len(s.Calls()); n != 2 {
		t.Errorf("expected exactly one request for the refused token (no retry), got %d in all", n)
	}
}

// an Enterprise host gets its own token, and github.com's never reaches it
func TestEnterprise_OwnToken(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	ghe := s.Host("ghe.example.com")
	ghe.Token = "ghe-token"
	ghe.AddRelease("o/r", fakegh.Release{Tag: "v2.0.0"})
	t.Setenv("GH_HOST", "ghe.example.com")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ghe-token")

	rel, err := GetLatestRelease(context.Background(), "ghe.example.com/o/r", provider.Spec{})
	if err != nil || rel.TagName != "v2.0.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if len(ghe.Auth) != 1 || ghe.Auth[0] != "Bearer ghe-token" {
		t.Errorf("the Enterprise host was sent %v", ghe.Auth)
	}
	if len(s.Auth) != 0 {
		t.Errorf("github.com was sent %v", s.Auth)
	}

	// GITHUB_ENTERPRISE_TOKEN comes second, and github.com's variables are not Enterprise's
	t.Setenv("GH_ENTERPRISE_TOKEN", "")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ghe-token")
	if _, err := GetLatestRelease(context.Background(), "ghe.example.com/o/r", provider.Spec{}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "ghe-token")
	ghe.Auth = nil
	if _, err := GetLatestRelease(context.Background(), "ghe.example.com/o/r", provider.Spec{}); err != nil {
		t.Fatal(err)
	}
	if len(ghe.Auth) != 0 {
		t.Errorf("github.com's token went to the Enterprise host: %v", ghe.Auth)
	}
}

// a download that redirects to another host is followed without the token
func TestDownload_ForeignRedirectDropsToken(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: "tool.tar.gz", Body: []byte("x")}}})
	var seen []string
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("payload"))
	}))
	t.Cleanup(foreign.Close)
	s.Fail = func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/releases/assets/") {
			return http.StatusFound, ""
		}
		return 0, ""
	}
	s.FailHeaders = http.Header{"Location": {foreign.URL + "/file"}}

	dest := t.TempDir()
	if err := DownloadAsset(context.Background(), src, "v1.0.0", "tool.tar.gz", dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "tool.tar.gz")); string(got) != "payload" {
		t.Errorf("the redirect was not followed: %q", got)
	}
	if len(seen) != 1 || seen[0] != "" {
		t.Errorf("the other host was sent %q", seen)
	}
}

// a rate limit stops the host's work with the time it resets, and nothing is asked of it until then
func TestRateLimit_NamesTheResetAndStops(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Open = true
	t.Setenv("GH_TOKEN", "")
	reset := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	s.Fail = func(*http.Request) (int, string) { return 403, `{"message":"API rate limit exceeded for 1.2.3.4."}` }
	s.FailHeaders = http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {strconv.FormatInt(reset.Unix(), 10)}}

	_, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if !errors.Is(err, ErrRateLimited) || !provider.IsRateLimited(err) {
		t.Fatalf("%v", err)
	}
	for _, want := range []string{"github.com", reset.Local().Format("15:04:05 MST"), "gitbin auth login github.com"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is not in %q", want, err)
		}
	}
	s.Fail = nil
	if _, err := GetLatestRelease(context.Background(), src, provider.Spec{}); !errors.Is(err, ErrRateLimited) {
		t.Errorf("the host is asked nothing until it resets: %v", err)
	}
	if n := len(s.Calls()); n != 1 {
		t.Errorf("%d requests, want the one", n)
	}
}

// a second ask for the same release is a conditional one, answered 304 and from the kept copy
func TestConditionalRequests(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.2.3", Assets: []fakegh.Asset{{Name: "a.tar.gz", Body: []byte("1")}}})
	for range 2 {
		rel, err := GetLatestRelease(context.Background(), src, provider.Spec{})
		if err != nil || rel.TagName != "v1.2.3" || len(rel.Assets) != 1 {
			t.Fatalf("%+v, %v", rel, err)
		}
	}
	if s.NotModified != 1 {
		t.Errorf("%d answered 304, want the second request's", s.NotModified)
	}
}

// with no token update checks are REST, never GraphQL, and a token makes them GraphQL batches
func TestBatch_AnonymousIsREST(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Open = true
	t.Setenv("GH_TOKEN", "")
	res := BatchLatestVersions(context.Background(), []BatchItem{{Key: "k", Source: src}}, "0s")
	if res[0].Err != nil || res[0].LatestTag != "v1.0.0" {
		t.Fatalf("%+v", res[0])
	}
	for _, c := range s.Calls() {
		if strings.Contains(c, "graphql") {
			t.Errorf("anonymous GraphQL: %v", s.Calls())
		}
	}
}

func TestGetLatestRelease(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.2.3", Assets: []fakegh.Asset{{Name: "tool-linux-amd64.tar.gz", Body: []byte("1234"), Digest: "sha256:ab"}}})

	rel, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v1.2.3" || len(rel.Assets) != 1 {
		t.Fatalf("got %+v", rel)
	}
	a := rel.Assets[0]
	if a.Name != "tool-linux-amd64.tar.gz" || a.Size != 4 || a.Digest != "sha256:ab" || a.ID == 0 {
		t.Errorf("unexpected asset: %+v", a)
	}
}

// a real tag is fetched as given, with no list
func TestGetReleaseByTag_ATagIsUsedAsGiven(t *testing.T) {
	s := fakeReleases(t, "rust-v0.167.0")
	rel, err := GetReleaseByTag(context.Background(), src, "rust-v0.167.0")
	if err != nil || rel.TagName != "rust-v0.167.0" {
		t.Fatalf("got %v, %v", rel.TagName, err)
	}
	for _, c := range s.Calls() {
		if strings.HasSuffix(c, "/releases") {
			t.Errorf("listed releases for a real tag: %v", s.Calls())
		}
	}
}

func TestFindLatestMatching(t *testing.T) {
	fakeReleases(t, "v2.1.0", "v2.2.0-rc.1", "v1.9.0")
	c, err := config.ParseConstraint("2")
	if err != nil {
		t.Fatal(err)
	}
	rel, err := FindLatestMatching(context.Background(), src, c, provider.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v2.1.0" {
		t.Errorf("expected v2.1.0 (highest non-prerelease major-2 release), got %s", rel.TagName)
	}
}

func TestFindLatestMatching_SkipsAPrereleaseNameGitHubDoesNotFlag(t *testing.T) {
	s := fakeAPI(t)
	for _, tag := range []string{"v1.2.0", "v1.3.0", "v1.4.0-rc.1"} {
		s.AddRelease("owner/repo", fakegh.Release{Tag: tag})
	}
	c, _ := config.ParseConstraint("1")
	rel, err := FindLatestMatching(context.Background(), src, c, provider.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v1.3.0" {
		t.Errorf("got %s, want v1.3.0: a pin takes no pre-release, flagged or only named", rel.TagName)
	}
}

func TestFindLatestMatching_NoMatch(t *testing.T) {
	fakeReleases(t, "v1.9.0")
	c, err := config.ParseConstraint("2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FindLatestMatching(context.Background(), src, c, provider.Spec{}); err == nil {
		t.Fatal("expected no-match error")
	}
}

// Every filepath.Join of an asset name downstream relies on this rejecting a crafted name.
func TestGetLatestRelease_RejectsUnsafeAssetName(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.2.3", Assets: []fakegh.Asset{{Name: "../evil"}}})
	if _, err := GetLatestRelease(context.Background(), src, provider.Spec{}); err == nil {
		t.Fatal("expected error for unsafe asset name")
	}
}

func TestDownloadAsset(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{
		{Name: "tool-linux-amd64.tar.gz", Body: []byte("linux")},
		{Name: "tool-darwin-arm64.tar.gz", Body: []byte("darwin")},
		{Name: "SHA256SUMS", Body: []byte("sums")},
	}})
	dest := t.TempDir()
	if err := DownloadAsset(context.Background(), src, "v1.0.0", "tool-*-amd64.tar.gz", dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "tool-linux-amd64.tar.gz"))
	if err != nil || string(got) != "linux" {
		t.Errorf("got %q, %v", got, err)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 1 {
		t.Errorf("only the matching asset is written, and nothing beside it: %v", entries)
	}
	if err := DownloadAsset(context.Background(), src, "v1.0.0", "nothing-*", dest); err == nil {
		t.Error("a pattern no asset matches is an error")
	}
}

func TestRateLimitDetection(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Fail = func(*http.Request) (int, string) { return 403, `{"message":"API rate limit exceeded for user"}` }
	_, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if !provider.IsRateLimited(err) {
		t.Errorf("expected rate limited error, got: %v", err)
	}
}

func TestNormalErrorIsNotARateLimit(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Fail = func(*http.Request) (int, string) { return 502, "bad gateway" }
	_, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if err == nil || provider.IsRateLimited(err) {
		t.Errorf("expected a plain error, got: %v", err)
	}
}

func TestValidAssetName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"tool-linux-amd64.tar.gz", true},
		{"", false},
		{".", false},
		{"..", false},
		{"../evil", false},
		{"sub/evil", false},
		{"/etc/passwd", false},
	}
	for _, c := range cases {
		if got := provider.ValidAssetName(c.name); got != c.want {
			t.Errorf("provider.ValidAssetName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestIsRateLimited(t *testing.T) {
	cases := []struct {
		input string
		want  bool
	}{
		{"gh: API rate limit exceeded", true},
		{"gh: HTTP 403: rate limit (remaining 0)", true},
		{"gh: some other error", false},
		{"", false},
		{"gh: Rate Limit Exceeded", true},
	}
	for _, c := range cases {
		err := fmt.Errorf("gh: %s", c.input)
		got := provider.IsRateLimited(err)
		if got != c.want {
			t.Errorf("provider.IsRateLimited(%q) = %v, want %v", c.input, got, c.want)
		}
	}
}

func TestIsRateLimited_NilError(t *testing.T) {
	if provider.IsRateLimited(nil) {
		t.Error("provider.IsRateLimited(nil) should be false")
	}
}

// a GitHub Enterprise host is asked anonymously: gitbin's token is github.com's alone
func TestEnterpriseHost_IsAskedAnonymously(t *testing.T) {
	s := fakeAPI(t)
	ghe := s.Host("ghe.example.com")
	ghe.AddRelease("org/tool", fakegh.Release{Tag: "v1.0.0"})
	ghe.AddRelease("org/tool", fakegh.Release{Tag: "v2.0.0", Assets: []fakegh.Asset{{Name: "tool-linux-amd64.tar.gz", Body: []byte("bin")}}})
	const source = "ghe.example.com/org/tool"
	ctx := context.Background()

	rel, err := GetLatestRelease(ctx, source, provider.Spec{})
	if err != nil || rel.TagName != "v2.0.0" || len(rel.Assets) != 1 {
		t.Fatalf("latest: %+v, %v", rel, err)
	}
	if rel, err := GetReleaseByTag(ctx, source, "v1.0.0"); err != nil || rel.TagName != "v1.0.0" {
		t.Errorf("by tag: %+v, %v", rel, err)
	}
	dest := t.TempDir()
	if err := DownloadAsset(ctx, source, "v2.0.0", "tool-*", dest); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "tool-linux-amd64.tar.gz")); err != nil || string(got) != "bin" {
		t.Errorf("download: %q, %v", got, err)
	}
	if len(ghe.Auth) != 0 {
		t.Errorf("a token was sent to the Enterprise host: %v", ghe.Auth)
	}
	if n := len(s.Calls()); n != 0 {
		t.Errorf("github.com was asked about an Enterprise host's project: %v", s.Calls())
	}
}

func TestEnterpriseHost_AbsentIsNotFound(t *testing.T) {
	s := fakeAPI(t)
	s.Host("ghe.example.com")
	_, err := GetLatestRelease(context.Background(), "ghe.example.com/org/nothing", provider.Spec{})
	if !errors.Is(err, provider.ErrNotFound) || !provider.Absent(err) {
		t.Errorf("a project that is not there is absent: %v", err)
	}
}

func TestFindLatestMatching_NoMatchIsAbsent(t *testing.T) {
	fakeReleases(t, "v1.0.0")
	c, _ := config.ParseConstraint("9")
	_, err := FindLatestMatching(context.Background(), src, c, provider.Spec{})
	if !errors.Is(err, provider.ErrNoMatch) {
		t.Errorf("a pin no release matches is ErrNoMatch: %v", err)
	}
}

// a release carrying only a pointer asset gets the pointed-at release's assets, while TagName stays its own
func TestPointerHop_OnGitHub(t *testing.T) {
	llama := provider.Spec{Pointer: "nightly-tag.txt"}
	s := fakeAPI(t)
	s.AddRelease("ggml-org/llama.cpp", fakegh.Release{Tag: "b1234", Prerelease: true, Assets: []fakegh.Asset{{Name: "llama-b1234-bin-linux-x64.tar.gz", Body: []byte("bin")}}})
	s.AddRelease("ggml-org/llama.cpp", fakegh.Release{Tag: "v0.2.0", Assets: []fakegh.Asset{{Name: "nightly-tag.txt", Body: []byte("b1234\n")}}})

	rel, err := provider.ReleaseFor(context.Background(), New(), "github.com/ggml-org/llama.cpp", "", llama)
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v0.2.0" || rel.DownloadTag() != "b1234" || len(rel.Assets) != 1 || rel.Assets[0].Name != "llama-b1234-bin-linux-x64.tar.gz" {
		t.Errorf("%+v", rel)
	}

	s.Fail = func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/releases/assets/") {
			return 502, "network error"
		}
		return 0, ""
	}
	if _, err := provider.ReleaseFor(context.Background(), New(), "github.com/ggml-org/llama.cpp", "", llama); err == nil {
		t.Fatal("expected an error when the pointer asset can't be fetched")
	}
}

// the Enterprise variables are for GH_HOST's host alone: any other host speaking GitHub's API is sent no Authorization
func TestEnterprise_VariablesAreForGHHostOnly(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	other := s.Host("probed.example.com")
	other.AddRelease("o/r", fakegh.Release{Tag: "v1.0.0"})
	t.Setenv("GH_HOST", "ghe.example.com")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ghe-token")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ghe-token")

	if _, err := GetLatestRelease(context.Background(), "probed.example.com/o/r", provider.Spec{}); err != nil {
		t.Fatal(err)
	}
	if len(other.Auth) != 0 {
		t.Errorf("a token went to a host GH_HOST does not name: %v", other.Auth)
	}
}

// an asset's exact name is a name before it is a glob
func TestDownloadAsset_ExactNameBeforeGlob(t *testing.T) {
	s := fakeAPI(t)
	odd := "tool[1].tar.gz"
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: odd, Body: []byte("odd")}, {Name: "tool1.tar.gz", Body: []byte("other")}}})
	dest := t.TempDir()
	if err := DownloadAsset(context.Background(), src, "v1.0.0", odd, dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, odd)); string(got) != "odd" {
		t.Errorf("%q", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "tool1.tar.gz")); err == nil {
		t.Error("the glob reading matched a second asset")
	}
}

func releaseRequests(s *fakegh.Server) (lists, latest int) {
	for _, c := range s.Calls() {
		switch {
		case strings.Contains(c, "/releases/latest"):
			latest++
		case strings.HasSuffix(c, "/releases") || strings.Contains(c, "/releases?"):
			lists++
		}
	}
	return lists, latest
}

func TestGetLatestRelease_FloatingIsOneLatestRequest(t *testing.T) {
	s := fakeReleases(t, "v3.0.0-rc.1", "v2.1.0", "v2.0.0")
	rel, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if err != nil || rel.TagName != "v2.1.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if lists, latest := releaseRequests(s); lists != 0 || latest != 1 {
		t.Errorf("lists %d, latest %d, calls %v", lists, latest, s.Calls())
	}
}

func count(s *fakegh.Server, part string) int {
	n := 0
	for _, c := range s.Calls() {
		if strings.Contains(c, part) {
			n++
		}
	}
	return n
}

func TestGetLatestRelease_OneLatestRequestWhenItsTagIsTheTemplates(t *testing.T) {
	s := fakeReleases(t, "v3.0.0-rc.1", "v2.1.0", "v2.0.0")
	rel, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if err != nil || rel.TagName != "v2.1.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if got := s.Calls(); len(got) != 1 || !strings.HasSuffix(got[0], "/releases/latest") {
		t.Errorf("calls %v", got)
	}
}

func TestGetLatestRelease_AnotherProductsTagsAreQueriedByPrefix(t *testing.T) {
	s := fakeAPI(t)
	for _, r := range []fakegh.Release{
		{Tag: "v2.42.1"},
		{Tag: "v2.44.0-rc.1", Prerelease: true},
		{Tag: "v2.43.0", Assets: []fakegh.Asset{{Name: "dua-v2.43.0-x86_64-pc-windows-msvc.zip", Body: []byte("x")}}},
		{Tag: "dua-core-v3.3.0"},
	} {
		s.AddRelease("any/repo", r)
	}
	s.Latest["any/repo"] = "dua-core-v3.3.0"

	rel, err := GetLatestRelease(context.Background(), "github.com/any/repo", provider.Spec{})
	if err != nil || rel.TagName != "v2.43.0" || len(rel.Assets) != 1 {
		t.Fatalf("%+v, %v", rel, err)
	}
	want := []string{"GET /repos/any/repo/releases/latest", "GET /repos/any/repo/git/matching-refs/tags/v", "GET /repos/any/repo/releases/tags/v2.43.0"}
	if fmt.Sprint(s.Calls()) != fmt.Sprint(want) {
		t.Errorf("calls %v, want %v", s.Calls(), want)
	}
	if count(s, "/releases?") != 0 {
		t.Errorf("a release list was read: %v", s.Calls())
	}
}

func TestGetLatestRelease_TagsWithNoReleaseAreSkipped(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "nightly"})
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.0.0"})
	s.Latest["owner/repo"] = "nightly"
	s.Tags["owner/repo"] = []string{"v2.0.0", "v1.5.0"}
	rel, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if err != nil || rel.TagName != "v1.0.0" {
		t.Fatalf("v2.0.0 and v1.5.0 are tags with no release: %+v, %v", rel, err)
	}
}

func TestGetLatestRelease_TagTemplates(t *testing.T) {
	for _, c := range []struct{ tmpl, tag string }{
		{"{version}", "16.0.0"},
		{"rust-v{version}", "rust-v0.167.0"},
		{"bun-v{version}", "bun-v1.3.13"},
		{"jq-{version}", "jq-1.8.1"},
		{"zcode-cli-v{version}", "zcode-cli-v3.18.0"},
		{"@biomejs/biome@{version}", "@biomejs/biome@2.0.4"},
	} {
		s := fakeAPI(t)
		s.AddRelease("owner/repo", fakegh.Release{Tag: c.tag})
		s.AddRelease("owner/repo", fakegh.Release{Tag: "v9.9.9"})
		s.Latest["owner/repo"] = "v9.9.9"
		rel, err := GetLatestRelease(context.Background(), src, provider.Spec{Tag: config.TagTemplate(c.tmpl)})
		if err != nil || rel.TagName != c.tag {
			t.Errorf("%s: %+v, %v", c.tmpl, rel, err)
		}
	}
}

func TestGetLatestRelease_NoTagThatMatchesIsSaidClearly(t *testing.T) {
	s := fakeReleases(t, "rel-16.0.0", "rel-15.0.0")
	_, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	want := `github.com/owner/repo: no release tag matches "v{version}" or "{version}" (latest is "rel-16.0.0"); add a registry entry with tag = "rel-{version}"`
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %s", err, want)
	}
	if count(s, "/releases?") != 0 {
		t.Errorf("calls %v", s.Calls())
	}
}

func TestGetLatestRelease_ABareTagRepoNeedsNoEntry(t *testing.T) {
	s := fakeReleases(t, "16.0.0", "15.0.0")
	rel, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if err != nil || rel.TagName != "16.0.0" || len(s.Calls()) != 1 {
		t.Errorf("the host's latest is taken in one request: %+v, %v, %v", rel, err, s.Calls())
	}

	s = fakeReleases(t, "tool-v1.0.0", "2.1.0", "2.0.0", "1.0.0")
	s.Latest["owner/repo"] = "tool-v1.0.0"
	rel, err = GetLatestRelease(context.Background(), src, provider.Spec{})
	if err != nil || rel.TagName != "2.1.0" {
		t.Fatalf("another product's latest falls back to the bare tags: %+v, %v", rel, err)
	}
	want := []string{"GET /repos/owner/repo/releases/latest", "GET /repos/owner/repo/git/matching-refs/tags/v", "GET /repos/owner/repo/git/matching-refs/tags", "GET /repos/owner/repo/releases/tags/2.1.0"}
	if fmt.Sprint(s.Calls()) != fmt.Sprint(want) {
		t.Errorf("the v tags are asked first, then every tag: %v", s.Calls())
	}

	s = fakeReleases(t, "tool-v1.0.0", "v3.0.0", "2.1.0")
	s.Latest["owner/repo"] = "tool-v1.0.0"
	if rel, err := GetLatestRelease(context.Background(), src, provider.Spec{}); err != nil || rel.TagName != "v3.0.0" || len(s.Calls()) != 3 {
		t.Errorf("a v tag that has a release is preferred, and the bare tags are not asked: %+v, %v, %v", rel, err, s.Calls())
	}
}

func TestReleaseFor_ABareTagRepoNeedsNoEntry(t *testing.T) {
	ctx := context.Background()
	s := fakeReleases(t, "14.2.0", "14.1.3", "14.1", "14.10.0", "140.0.0", "13.0.0")
	rel, err := provider.ReleaseFor(ctx, New(), src, "14.2.0", provider.Spec{})
	if err != nil || rel.TagName != "14.2.0" {
		t.Fatalf("an exact pin: %+v, %v", rel, err)
	}
	if got := s.Calls(); len(got) != 2 || got[0] != "GET /repos/owner/repo/releases/tags/v14.2.0" || got[1] != "GET /repos/owner/repo/releases/tags/14.2.0" {
		t.Errorf("the v tag is fetched first, then the bare one: %v", got)
	}
	rel, err = provider.ReleaseFor(ctx, New(), src, "14", provider.Spec{})
	if err != nil || rel.TagName != "14.10.0" {
		t.Fatalf("a range pin: %+v, %v", rel, err)
	}
	if rel, err := provider.ReleaseFor(ctx, New(), src, "14.1", provider.Spec{}); err != nil || rel.TagName != "14.1.3" {
		t.Errorf("a minor pin: %+v, %v", rel, err)
	}
	if _, err := provider.ReleaseFor(ctx, New(), src, "99", provider.Spec{}); !errors.Is(err, provider.ErrNoMatch) {
		t.Errorf("%v", err)
	}
	if _, err := provider.ReleaseFor(ctx, New(), src, "9.9.9", provider.Spec{}); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("neither form of an exact tag: %v", err)
	}
}

func TestFindLatestMatching_AMajorOnlyTagIsInItsLine(t *testing.T) {
	fakeReleases(t, "v14", "v14.2.0", "v140.0.0", "v14.10.0", "v15.0.0")
	c, _ := config.ParseConstraint("14")
	tags, err := matchingTags(context.Background(), repoRef{host: "github.com", owner: "owner", repo: "repo"}, provider.LinePrefix("v{version}", c))
	if err != nil || len(tags) != 4 {
		t.Fatalf("%v, %v", tags, err)
	}
	if got := provider.Newest(tags, provider.Spec{}, c); fmt.Sprint(got) != "[v14.10.0 v14.2.0 v14]" {
		t.Errorf("@14 finds v14 and v14.2.0, not v140.0.0: %v", got)
	}
	c, _ = config.ParseConstraint("14.2")
	if got := provider.Newest(tags, provider.Spec{}, c); fmt.Sprint(got) != "[v14.2.0]" {
		t.Errorf("%v", got)
	}
}

func TestGetLatestRelease_OnlyPrereleasesIsAbsentFromTheLatest(t *testing.T) {
	s := fakeReleases(t, "v2.0.0-rc.1", "v1.0.0-alpha.1")
	_, err := GetLatestRelease(context.Background(), src, provider.Spec{})
	if !provider.Absent(err) || len(s.Calls()) != 1 {
		t.Fatalf("%v, %v", err, s.Calls())
	}
}

func TestGetReleaseByTag_ATagIsFetchedAsGivenWithNoList(t *testing.T) {
	s := fakeReleases(t, "rust-v0.167.0")
	rel, err := GetReleaseByTag(context.Background(), src, "rust-v0.167.0")
	if err != nil || rel.TagName != "rust-v0.167.0" {
		t.Fatalf("got %v, %v", rel.TagName, err)
	}
	if got := s.Calls(); len(got) != 1 || got[0] != "GET /repos/owner/repo/releases/tags/rust-v0.167.0" {
		t.Errorf("calls %v", got)
	}
	if _, err := GetReleaseByTag(context.Background(), src, "0.167.0"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("a version is not a tag: %v", err)
	}
}

func TestFindLatestMatching_QueriesTheLinesPrefix(t *testing.T) {
	s := fakeReleases(t, "v2.1.0", "v2.0.0", "v1.4.0", "v1.10.0", "v1.4.1-rc.1")
	c, _ := config.ParseConstraint("1")
	rel, err := FindLatestMatching(context.Background(), src, c, provider.Spec{})
	if err != nil || rel.TagName != "v1.10.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	want := []string{"GET /repos/owner/repo/git/matching-refs/tags/v1", "GET /repos/owner/repo/releases/tags/v1.10.0"}
	if fmt.Sprint(s.Calls()) != fmt.Sprint(want) {
		t.Errorf("calls %v, want %v", s.Calls(), want)
	}
	c, _ = config.ParseConstraint("1.4")
	if rel, err := FindLatestMatching(context.Background(), src, c, provider.Spec{}); err != nil || rel.TagName != "v1.4.0" {
		t.Errorf("a minor pin: %+v, %v", rel, err)
	}
}

func TestFindLatestMatching_PrefixedTemplateAndSlashedTag(t *testing.T) {
	s := fakeAPI(t)
	for _, tag := range []string{"@biomejs/biome@2.0.4", "@biomejs/biome@2.1.0", "@biomejs/biome@3.0.0", "@biomejs/cli@2.9.0", "v2.5.0"} {
		s.AddRelease("owner/repo", fakegh.Release{Tag: tag})
	}
	c, _ := config.ParseConstraint("2")
	rel, err := FindLatestMatching(context.Background(), src, c, provider.Spec{Tag: "@biomejs/biome@{version}"})
	if err != nil || rel.TagName != "@biomejs/biome@2.1.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if count(s, "/git/matching-refs/tags/@biomejs/biome@2") != 1 {
		t.Errorf("calls %v", s.Calls())
	}
}

func TestMatchingTags_Pages(t *testing.T) {
	var tags []string
	for i := 1; i <= 250; i++ {
		tags = append(tags, fmt.Sprintf("v1.0.%d", i))
	}
	s := fakeAPI(t)
	s.Releases["owner/repo"] = nil
	s.Tags["owner/repo"] = tags
	got, err := matchingTags(context.Background(), repoRef{host: "github.com", owner: "owner", repo: "repo"}, "v1.")
	if err != nil || len(got) != 250 {
		t.Fatalf("%d tags, %v", len(got), err)
	}
	if n := count(s, "/git/matching-refs/tags/v1."); n != 3 {
		t.Errorf("%d requests: %v", n, s.Calls())
	}
}

func TestRestLatest_TemplateAndPin(t *testing.T) {
	s := fakeAPI(t)
	for _, tag := range []string{"bun-v1.2.0", "bun-v1.3.13", "bun-v2.0.0"} {
		s.AddRelease("owner/repo", fakegh.Release{Tag: tag})
	}
	s.AddRelease("owner/repo", fakegh.Release{Tag: "canary", Prerelease: true})
	s.Latest["owner/repo"] = "bun-v1.3.13"
	spec := provider.Spec{Tag: "bun-v{version}"}
	pin, _ := config.ParseConstraint("1")
	ctx := context.Background()
	if res := restLatest(ctx, BatchItem{Key: "a", Source: src, Spec: spec}); res.Err != nil || res.LatestTag != "bun-v1.3.13" {
		t.Errorf("floating: %+v", res)
	}
	if res := restLatest(ctx, BatchItem{Key: "a", Source: src, Pin: pin, Spec: spec}); res.Err != nil || res.LatestTag != "bun-v1.3.13" {
		t.Errorf("pinned: %+v", res)
	}
	res := restLatest(ctx, BatchItem{Key: "a", Source: src, Pin: pin})
	if !errors.Is(res.Err, provider.ErrNoMatch) {
		t.Errorf("pinned under the default template: %+v", res)
	}
	if count(s, "/releases/tags/") != 0 || count(s, "/releases?") != 0 {
		t.Errorf("an update check asks for no release but the latest: %v", s.Calls())
	}
}
