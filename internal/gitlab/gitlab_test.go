package gitlab_test

import (
	"context"
	"errors"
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
	"github.com/meop/gitbin/internal/fakegitlab"
	"github.com/meop/gitbin/internal/gitlab"
	"github.com/meop/gitbin/internal/httpc"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/token"
)

const src = "gitlab.com/group/sub/tool"

var ctx = context.Background()

func withHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GITBIN_TEST_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "AppData", "Local"))
}

func fake(t *testing.T, tags ...string) *fakegitlab.Server {
	t.Helper()
	withHome(t)
	s := fakegitlab.New(t)
	for _, tag := range slices.Backward(tags) {
		s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: tag})
	}
	return s
}

func TestLatest_IsTheNewestStableAndNeverUpcoming(t *testing.T) {
	s := fake(t, "v3.0.0", "v2.1.0-rc.1", "v2.0.0", "v1.0.0")
	s.Releases["group/sub/tool"][0].Upcoming = true

	rel, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
	if err != nil || rel.TagName != "v2.0.0" || rel.IsPrerelease {
		t.Fatalf("%+v, %v", rel, err)
	}
}

func TestLatest_NothingStableIsNoMatch(t *testing.T) {
	fake(t, "v1.0.0-rc.1")
	_, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
	if !provider.Absent(err) {
		t.Errorf("%v", err)
	}
	_, err = gitlab.New().GetLatestRelease(ctx, "gitlab.com/no/such", provider.Spec{})
	if !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("an unknown project is not found: %v", err)
	}
}

func TestNestedGroupsAreOneEscapedProjectID(t *testing.T) {
	s := fake(t, "v1.0.0")
	if _, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{}); err != nil {
		t.Fatal(err)
	}
	if calls := s.Calls(); len(calls) == 0 || !strings.HasPrefix(calls[0], "GET /api/v4/projects/group%2Fsub%2Ftool/releases") {
		t.Errorf("calls %v", calls)
	}
}

func TestPins(t *testing.T) {
	s := fake(t, "v3.0.0", "v2.5.0", "v2.4.1", "v2.4.0-rc.1", "v2.4.0", "v1.0.0")
	s.Releases["group/sub/tool"][0].Upcoming = true
	g := gitlab.New()

	for _, tc := range []struct{ pin, want string }{{"2", "v2.5.0"}, {"2.4", "v2.4.1"}, {"1", "v1.0.0"}} {
		c, err := config.ParseConstraint(tc.pin)
		if err != nil {
			t.Fatal(err)
		}
		rel, err := g.FindLatestMatching(ctx, src, c, provider.Spec{})
		if err != nil || rel.TagName != tc.want {
			t.Errorf("pin %s: %+v, %v; want %s", tc.pin, rel, err, tc.want)
		}
	}
	if c, _ := config.ParseConstraint("3"); true {
		if _, err := g.FindLatestMatching(ctx, src, c, provider.Spec{}); !provider.Absent(err) {
			t.Errorf("an upcoming release is not matched: %v", err)
		}
	}

	// a tag is fetched as given, a prerelease is there for the asking, and a version is not a tag
	rel, err := g.GetReleaseByTag(ctx, src, "v2.4.1")
	if err != nil || rel.TagName != "v2.4.1" {
		t.Errorf("%+v, %v", rel, err)
	}
	rel, err = g.GetReleaseByTag(ctx, src, "v2.4.0-rc.1")
	if err != nil || !rel.IsPrerelease {
		t.Errorf("%+v, %v", rel, err)
	}
	rel, err = g.GetReleaseByTag(ctx, src, "v3.0.0")
	if err != nil || rel.TagName != "v3.0.0" {
		t.Errorf("an exact pin of an upcoming release is explicit: %+v, %v", rel, err)
	}
	if _, err := g.GetReleaseByTag(ctx, src, "9.9.9"); !provider.Absent(err) {
		t.Errorf("%v", err)
	}
	if _, err := g.GetReleaseByTag(ctx, src, "2.4.1"); !provider.Absent(err) {
		t.Errorf("no list is read for the tag a version would be under: %v", err)
	}
}

func TestLinksAreAssets(t *testing.T) {
	s := fake(t)
	s.AddRelease("group/sub/tool", fakegitlab.Release{
		Tag:    "v1.0.0",
		Assets: []fakegitlab.Asset{{Name: "tool_linux_amd64.tar.gz", Body: []byte("a")}, {Name: "checksums.txt", Body: []byte("c")}},
		Links: []fakegitlab.Link{
			{Name: "Windows build", URL: "https://example.org/dl/tool%2Ewindows.zip", Type: "package"},
			{Name: "container", URL: "registry.example.org/tool:1", Type: "image"},
			{Name: "tool_linux_amd64.tar.gz", URL: "https://example.org/dup", Type: "other"},
			{Name: "a/b", URL: "https://example.org/", Type: "other"},
		},
	})
	rel, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range rel.Assets {
		names = append(names, a.Name)
		if a.Size != 0 || a.Digest != "" || a.ID != 0 || !strings.HasPrefix(a.URL, "http") {
			t.Errorf("a link carries only a name and a URL: %+v", a)
		}
	}
	want := "tool_linux_amd64.tar.gz checksums.txt tool.windows.zip"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("assets %q, want %q", got, want)
	}
}

func TestDownloadAsset(t *testing.T) {
	s := fake(t)
	s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v1.0.0", Assets: []fakegitlab.Asset{
		{Name: "tool_linux_amd64.tar.gz", Body: []byte("linux")}, {Name: "tool_windows.zip", Body: []byte("win")}}})
	dest := t.TempDir()
	if err := gitlab.New().DownloadAsset(ctx, src, "v1.0.0", "tool_linux_*", dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "tool_linux_amd64.tar.gz")); string(got) != "linux" {
		t.Errorf("%q", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "tool_windows.zip")); err == nil {
		t.Error("an asset the pattern does not match was fetched")
	}
	if err := gitlab.New().DownloadAsset(ctx, src, "v1.0.0", "nothing*", dest); err == nil {
		t.Error("a pattern nothing matches is an error")
	}
}

func TestChecksums_ReadsAnyChecksumListInTheRelease(t *testing.T) {
	s := fake(t)
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v1.0.0", Assets: []fakegitlab.Asset{
		{Name: "tool_linux.tar.gz"}, {Name: "tool_win.zip"}, {Name: "tool_mac.tar.gz"},
		{Name: "checksums.txt", Body: []byte(a + "  tool_linux.tar.gz\n" + b + " *tool_win.zip\n")}}})
	g := gitlab.New()
	rel, _ := g.GetLatestRelease(ctx, src, provider.Spec{})
	sums, err := g.Checksums(ctx, src, rel, rel.Assets)
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 2 || sums["tool_linux.tar.gz"] != a || sums["tool_win.zip"] != b {
		t.Errorf("%v: an asset not in the list has no checksum, and the list is not one", sums)
	}

	// no list, no checksums, no error
	s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v2.0.0", Assets: []fakegitlab.Asset{{Name: "tool.tar.gz"}}})
	rel, _ = g.GetLatestRelease(ctx, src, provider.Spec{})
	if sums, err := g.Checksums(ctx, src, rel, rel.Assets); err != nil || len(sums) != 0 {
		t.Errorf("%v, %v", sums, err)
	}
}

func TestToken_Precedence(t *testing.T) {
	s := fake(t, "v1.0.0")
	g := gitlab.New()
	get := func() {
		t.Helper()
		if _, err := g.GetLatestRelease(ctx, src, provider.Spec{}); err != nil {
			t.Fatal(err)
		}
	}

	get()
	if len(s.Auth) != 0 {
		t.Errorf("anonymous sent %v", s.Auth)
	}
	if _, err := token.Save("gitlab.com", "file-token"); err != nil {
		t.Fatal(err)
	}
	s.Token = "file-token"
	get()
	if got := s.Auth[len(s.Auth)-1]; got != "Bearer file-token" {
		t.Errorf("sent %q", got)
	}
	t.Setenv("GITLAB_TOKEN", "env-token")
	s.Token = "env-token"
	get()
	if got := s.Auth[len(s.Auth)-1]; got != "Bearer env-token" {
		t.Errorf("the environment comes before the file: %q", got)
	}
	if tok, src := gitlab.Token("gitlab.com"); tok != "env-token" || src.Name != "GITLAB_TOKEN" || !src.FromEnv() {
		t.Errorf("%q from %v", tok, src)
	}
}

func TestSelfManaged_FileOnlyAndOwnToken(t *testing.T) {
	s := fake(t)
	h := s.Host("git.example.org")
	h.AddRelease("team/tool", fakegitlab.Release{Tag: "v1.0.0"})
	h.Token = "self-token"
	t.Setenv("GITLAB_TOKEN", "gitlab-com-token")
	t.Setenv("GH_TOKEN", "x")
	g := gitlab.New()

	// GITLAB_TOKEN is gitlab.com's, so a self-managed host is asked with no token
	h.Open = true
	if _, err := g.GetLatestRelease(ctx, "git.example.org/team/tool", provider.Spec{}); err != nil {
		t.Fatal(err)
	}
	if len(h.Auth) != 0 {
		t.Errorf("gitlab.com's token went to %v", h.Auth)
	}
	if _, err := token.Save("git.example.org", "self-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.GetLatestRelease(ctx, "git.example.org/team/tool", provider.Spec{}); err != nil {
		t.Fatal(err)
	}
	// the permalink and the release it redirects to are two requests, each with the token
	if len(h.Auth) != 2 || slices.Compact(slices.Clone(h.Auth))[0] != "Bearer self-token" || h.Auth[0] != h.Auth[1] {
		t.Errorf("sent %v", h.Auth)
	}
	if len(s.Auth) != 0 {
		t.Errorf("gitlab.com was sent %v", s.Auth)
	}
}

func TestDownload_ForeignRedirectDropsTheToken(t *testing.T) {
	s := fake(t)
	var seen []string
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization")+"|"+r.Header.Get("Private-Token"))
		_, _ = w.Write([]byte("from storage"))
	}))
	t.Cleanup(foreign.Close)
	s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v1.0.0", Assets: []fakegitlab.Asset{{Name: "tool.tar.gz", Redirect: foreign.URL + "/object"}}})
	t.Setenv("GITLAB_TOKEN", fakegitlab.Token)

	dest := t.TempDir()
	if err := gitlab.New().DownloadAsset(ctx, src, "v1.0.0", "tool.tar.gz", dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "tool.tar.gz")); string(got) != "from storage" {
		t.Errorf("%q", got)
	}
	if len(seen) != 1 || seen[0] != "|" {
		t.Errorf("the other host was sent %q", seen)
	}
	if len(s.Auth) == 0 || s.Auth[0] != "Bearer "+fakegitlab.Token {
		t.Errorf("the host itself is sent the token as a Bearer: %v", s.Auth)
	}
}

func TestRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers func(reset time.Time) http.Header
	}{
		{"RateLimit-Reset", func(r time.Time) http.Header {
			return http.Header{"Ratelimit-Remaining": {"0"}, "Ratelimit-Reset": {strconv.FormatInt(r.Unix(), 10)}}
		}},
		{"Retry-After", func(r time.Time) http.Header {
			return http.Header{"Retry-After": {strconv.Itoa(int(time.Until(r).Seconds()))}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fake(t, "v1.0.0")
			reset := time.Now().Add(30 * time.Second).Truncate(time.Second)
			s.Fail = func(*http.Request) (int, string) { return 429, "Retry later" }
			s.FailHeaders = tc.headers(reset)
			_, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
			if !errors.Is(err, provider.ErrRateLimited) {
				t.Fatalf("%v", err)
			}
			for _, want := range []string{"gitlab.com", "resets at", "gitbin auth login gitlab.com"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%q is not in %q", want, err)
				}
			}
			s.Fail = nil
			if _, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{}); !errors.Is(err, provider.ErrRateLimited) {
				t.Errorf("a limited host is asked nothing more: %v", err)
			}
			if n := len(s.Calls()); n != 1 {
				t.Errorf("%d requests", n)
			}
		})
	}
}

func TestConditionalRequests(t *testing.T) {
	s := fake(t, "v1.0.0")
	g := gitlab.New()
	for range 2 {
		if rel, err := g.GetLatestRelease(ctx, src, provider.Spec{}); err != nil || rel.TagName != "v1.0.0" {
			t.Fatalf("%+v, %v", rel, err)
		}
	}
	if s.NotModified != 1 {
		t.Errorf("%d answered 304", s.NotModified)
	}
}

func TestBatchLatestVersions(t *testing.T) {
	s := fake(t, "v2.1.0", "v2.0.0", "v1.4.0")
	s.AddRelease("other/proj", fakegitlab.Release{Tag: "v9.0.0"})
	pin, _ := config.ParseConstraint("1")
	res := gitlab.New().BatchLatestVersions(ctx, []provider.BatchItem{
		{Key: "a", Source: src},
		{Key: "b", Source: src, Pin: pin},
		{Key: "c", Source: "gitlab.com/other/proj"},
		{Key: "d", Source: "gitlab.com/none/here"},
		{Key: "e", Source: "bad"},
	}, "0s")
	for i, want := range []string{"v2.1.0", "v1.4.0", "v9.0.0"} {
		if res[i].Err != nil || res[i].LatestTag != want || res[i].Key != string(rune('a'+i)) {
			t.Errorf("%d: %+v, want %s", i, res[i], want)
		}
	}
	if !provider.Absent(res[3].Err) || res[4].Err == nil {
		t.Errorf("%+v %+v", res[3], res[4])
	}
}

func TestUser(t *testing.T) {
	fake(t)
	login, err := gitlab.New().User(ctx, "gitlab.com", fakegitlab.Token)
	if err != nil || login != "tester" {
		t.Errorf("%q, %v", login, err)
	}
	if _, err := gitlab.New().User(ctx, "gitlab.com", "wrong"); !errors.Is(err, provider.ErrAuthFailed) {
		t.Errorf("a token GitLab turns away: %v", err)
	}
	if _, err := gitlab.New().User(ctx, "gitlab.com", ""); err == nil {
		t.Error("no token has no user")
	}
}

// a page answered from the kept copy still says there is a next one, so a tag query is read to its end across cached pages
func TestPagination_ContinuesAcrossCachedPages(t *testing.T) {
	s := fake(t)
	for i := 249; i >= 0; i-- {
		s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v1." + strconv.Itoa(i) + ".0"})
	}
	s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v2.0.0"})
	pin, _ := config.ParseConstraint("1")
	cached := httpc.WithTTL(ctx, time.Hour)

	for i := range 2 {
		rel, err := gitlab.New().FindLatestMatching(cached, src, pin, provider.Spec{})
		if err != nil || rel.TagName != "v1.249.0" {
			t.Fatalf("read %d: %+v, %v", i, rel, err)
		}
	}
	if n := len(s.Calls()); n != 4 {
		t.Errorf("%d requests %v: the three pages and the release were asked for once, and the second read came from the kept copies", n, s.Calls())
	}
}

// a link to a private file lands on a sign-in page, which is an error and never the asset
func TestDownload_AWebPageIsNotTheAsset(t *testing.T) {
	s := fake(t)
	signIn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/sign_in" {
			_, _ = w.Write([]byte("plain body at the sign-in path"))
			return
		}
		http.Redirect(w, r, "/users/sign_in", http.StatusFound)
	}))
	t.Cleanup(signIn.Close)
	s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v1.0.0", Assets: []fakegitlab.Asset{
		{Name: "html.tar.gz", HTML: true}, {Name: "redirected.tar.gz", Redirect: signIn.URL + "/private"}, {Name: "fine.tar.gz", Body: []byte("x")}}})
	dest := t.TempDir()
	for _, name := range []string{"html.tar.gz", "redirected.tar.gz"} {
		err := gitlab.New().DownloadAsset(ctx, src, "v1.0.0", name, dest)
		if err == nil || !strings.Contains(err.Error(), "gitbin auth login gitlab.com") || !strings.Contains(err.Error(), "web page") {
			t.Errorf("%s: %v", name, err)
		}
		if _, serr := os.Stat(filepath.Join(dest, name)); serr == nil {
			t.Errorf("%s was saved", name)
		}
	}
	if err := gitlab.New().DownloadAsset(ctx, src, "v1.0.0", "fine.tar.gz", dest); err != nil {
		t.Error(err)
	}
}

// a link's title is replaced by its URL's last part only when that is a file's name, not a version's ".0"
func TestLinkNames_URLNameOnlyWhenItIsAFile(t *testing.T) {
	s := fake(t)
	s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v2.1.0", Links: []fakegitlab.Link{
		{Name: "Linux build", URL: "https://example.org/tool/v2.1.0?os=linux", Type: "package"},
		{Name: "Windows build", URL: "https://example.org/dl/tool%2Ewindows.zip?x=1", Type: "package"},
		{Name: "Mac build", URL: "https://example.org/dl/tool.AppImage", Type: "package"},
	}})
	rel, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range rel.Assets {
		names = append(names, a.Name)
	}
	if got := strings.Join(names, "|"); got != "Linux build|tool.windows.zip|tool.AppImage" {
		t.Errorf("%q", got)
	}
}

// an asset's exact name is a name before it is a glob
func TestDownloadAsset_ExactNameBeforeGlob(t *testing.T) {
	s := fake(t)
	odd := "tool[1].tar.gz"
	s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v1.0.0", Assets: []fakegitlab.Asset{
		{Name: odd, Body: []byte("odd")}, {Name: "tool1.tar.gz", Body: []byte("other")}}})
	dest := t.TempDir()
	if err := gitlab.New().DownloadAsset(ctx, src, "v1.0.0", odd, dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, odd)); string(got) != "odd" {
		t.Errorf("%q", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "tool1.tar.gz")); err == nil {
		t.Error("the glob reading matched a second asset")
	}
}

// asked counts tag queries, release lists (never asked) and permalinks.
func asked(s *fakegitlab.Server) (tags, lists, permalinks int) {
	for _, c := range s.Calls() {
		switch {
		case strings.Contains(c, "/releases/permalink/latest"):
			permalinks++
		case strings.Contains(c, "/repository/tags"):
			tags++
		case strings.HasSuffix(c, "/releases") || strings.Contains(c, "/releases?"):
			lists++
		}
	}
	return tags, lists, permalinks
}

func TestLatest_UsesThePermalinkAloneAndFollowsItsRedirect(t *testing.T) {
	s := fake(t, "v2.0.0", "v1.0.0")
	s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: "v2.1.0", Assets: []fakegitlab.Asset{{Name: "tool_linux_amd64.tar.gz", Body: []byte("x")}}})

	rel, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
	if err != nil || rel.TagName != "v2.1.0" || len(rel.Assets) != 1 {
		t.Fatalf("%+v, %v", rel, err)
	}
	if tags, lists, links := asked(s); tags != 0 || lists != 0 || links != 1 {
		t.Errorf("tags %d, lists %d, permalinks %d, calls %v", tags, lists, links, s.Calls())
	}
}

func TestLatest_AskstheTagsWhenThePermalinkIsNotTheTemplates(t *testing.T) {
	t.Run("a tag that names a prerelease", func(t *testing.T) {
		s := fake(t, "v2.1.0-rc.1", "v2.0.0", "v1.0.0")
		rel, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
		if err != nil || rel.TagName != "v2.0.0" {
			t.Fatalf("%+v, %v", rel, err)
		}
		if tags, lists, links := asked(s); tags != 1 || lists != 0 || links != 1 {
			t.Errorf("tags %d, lists %d, permalinks %d, calls %v", tags, lists, links, s.Calls())
		}
		if got := s.Calls(); !slices.Contains(got, "GET /api/v4/projects/group%2Fsub%2Ftool/repository/tags") {
			t.Errorf("the tag query is the tag list, searched: %v", got)
		}
	})
	t.Run("an upcoming release", func(t *testing.T) {
		s := fake(t, "v2.0.0", "v1.0.0")
		s.Fail = func(r *http.Request) (int, string) {
			if strings.HasSuffix(r.URL.Path, "/releases/permalink/latest") {
				return http.StatusOK, `{"tag_name":"v9.0.0","upcoming_release":true,"assets":{"links":[]}}`
			}
			return 0, ""
		}
		rel, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
		if err != nil || rel.TagName != "v2.0.0" {
			t.Fatalf("%+v, %v", rel, err)
		}
		if tags, lists, _ := asked(s); tags != 1 || lists != 0 {
			t.Errorf("calls %v", s.Calls())
		}
	})
	t.Run("a project that tags another way", func(t *testing.T) {
		s := fake(t, "rel-16.0.0", "rel-15.0.0")
		_, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
		want := `gitlab.com/group/sub/tool: no release tag matches "v{version}" or "{version}" (latest is "rel-16.0.0"); add a registry entry with tag = "rel-{version}"`
		if err == nil || err.Error() != want {
			t.Errorf("%v, want %s", err, want)
		}
		rel, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{Tag: "rel-{version}"})
		if err != nil || rel.TagName != "rel-16.0.0" {
			t.Errorf("%+v, %v", rel, err)
		}
		if _, lists, _ := asked(s); lists != 0 {
			t.Errorf("calls %v", s.Calls())
		}
	})
	t.Run("a host without the permalink has no latest", func(t *testing.T) {
		s := fake(t, "v2.0.0", "v1.0.0")
		s.Fail = func(r *http.Request) (int, string) {
			if strings.HasSuffix(r.URL.Path, "/releases/permalink/latest") {
				return http.StatusNotFound, `{"message":"404 Not Found"}`
			}
			return 0, ""
		}
		if _, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{}); !provider.Absent(err) {
			t.Fatalf("%v", err)
		}
		if tags, lists, _ := asked(s); tags != 0 || lists != 0 {
			t.Errorf("calls %v", s.Calls())
		}
	})
	t.Run("a failure that is not an absence is the answer", func(t *testing.T) {
		s := fake(t, "v2.0.0")
		s.Fail = func(r *http.Request) (int, string) {
			if strings.HasSuffix(r.URL.Path, "/releases/permalink/latest") {
				return http.StatusBadGateway, "bad gateway"
			}
			return 0, ""
		}
		if _, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{}); err == nil {
			t.Fatal("no error")
		}
		if tags, lists, _ := asked(s); tags != 0 || lists != 0 {
			t.Errorf("calls %v", s.Calls())
		}
	})
}

func TestTagTemplates(t *testing.T) {
	s := fake(t)
	for _, tag := range []string{"zcode-cli-v3.18.0", "zcode-cli-v3.17.2", "v3.19.0", "zcode-cli-v4.0.0-rc.1"} {
		s.AddRelease("group/sub/tool", fakegitlab.Release{Tag: tag})
	}
	s.Tags["group/sub/tool"] = []string{"zcode-cli-v3.20.0"}
	spec := provider.Spec{Tag: "zcode-cli-v{version}"}
	g := gitlab.New()

	rel, err := g.GetLatestRelease(ctx, src, spec)
	if err != nil || rel.TagName != "zcode-cli-v3.18.0" {
		t.Fatalf("the permalink is the latest release, and fits: %+v, %v", rel, err)
	}
	pin, _ := config.ParseConstraint("3")
	rel, err = g.FindLatestMatching(ctx, src, pin, spec)
	if err != nil || rel.TagName != "zcode-cli-v3.18.0" {
		t.Fatalf("a tag with no release is passed over: %+v, %v", rel, err)
	}
	rel, err = g.FindLatestMatching(ctx, src, pin, provider.Spec{})
	if err != nil || rel.TagName != "v3.19.0" {
		t.Errorf("the default template's tags are another stream: %+v, %v", rel, err)
	}
}

func TestPinsAndExactTagsAreNeverTheLatest(t *testing.T) {
	s := fake(t, "v2.1.0", "v2.0.0", "v1.4.0")
	g := gitlab.New()
	pin, _ := config.ParseConstraint("1")
	if rel, err := g.FindLatestMatching(ctx, src, pin, provider.Spec{}); err != nil || rel.TagName != "v1.4.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if rel, err := g.GetReleaseByTag(ctx, src, "v2.0.0"); err != nil || rel.TagName != "v2.0.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if tags, lists, links := asked(s); tags != 1 || lists != 0 || links != 0 {
		t.Errorf("tags %d, lists %d, permalinks %d, calls %v", tags, lists, links, s.Calls())
	}
	if got := s.Calls(); !slices.Contains(got, "GET /api/v4/projects/group%2Fsub%2Ftool/releases/v1%2E4%2E0") {
		t.Errorf("the release of the tag found is fetched by tag: %v", got)
	}
}

func TestBatch_FloatingChecksUseThePermalink(t *testing.T) {
	s := fake(t, "v2.1.0", "v2.0.0")
	res := gitlab.New().BatchLatestVersions(ctx, []provider.BatchItem{{Key: "a", Source: src}}, "0s")
	if res[0].Err != nil || res[0].LatestTag != "v2.1.0" {
		t.Fatalf("%+v", res[0])
	}
	if tags, lists, links := asked(s); tags != 0 || lists != 0 || links != 1 {
		t.Errorf("tags %d, lists %d, permalinks %d, calls %v", tags, lists, links, s.Calls())
	}
}

func TestBareTagProjectNeedsNoEntry(t *testing.T) {
	fake(t, "16.0.0", "14.2.0", "14", "140.0.0", "15.0.0")
	rel, err := gitlab.New().GetLatestRelease(ctx, src, provider.Spec{})
	if err != nil || rel.TagName != "16.0.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if rel, err := provider.ReleaseFor(ctx, gitlab.New(), src, "14.2.0", provider.Spec{}); err != nil || rel.TagName != "14.2.0" {
		t.Errorf("an exact pin: %+v, %v", rel, err)
	}
	if rel, err := provider.ReleaseFor(ctx, gitlab.New(), src, "14", provider.Spec{}); err != nil || rel.TagName != "14.2.0" {
		t.Errorf("a range pin: %+v, %v", rel, err)
	}
	c, _ := config.ParseConstraint("14")
	res := gitlab.New().BatchLatestVersions(ctx, []provider.BatchItem{{Key: "k", Source: src, Pin: c}}, "")
	if res[0].Err != nil || res[0].LatestTag != "14.2.0" {
		t.Errorf("%+v", res[0])
	}
}
