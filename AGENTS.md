# AGENTS.md

## After every code change

Run all five — do not skip any:

```sh
go build -o gitbin ./cmd/gitbin
go test ./...
gofmt -w .
dprint fmt
golangci-lint run ./...
```

`dprint fmt` formats the markdown, with the settings in `dprint.json`; CI runs `dprint check`.

Tests that access gitbin state must call the package's `withHome(t)` helper. That helper sets `GITBIN_TEST_HOME` and the
platform home variables to a fresh temporary directory. The store package deliberately refuses to resolve the real user
home from a Go test binary when `GITBIN_TEST_HOME` is absent. Never weaken or bypass this guard; filesystem and tidy
tests can delete installed tools, manifests, cached assets, or user fonts if they reach a real profile.

On Windows a font is installed by a registry value as well as a file, and the registry is the real user's whatever home
gitbin was pointed at. The same guard therefore covers it (`fontRegistry`, `font_windows.go`): under a test home the
registry is stood in for by a directory there, and a test with no test home can neither register nor unregister a font.
A test that wants a font to read as installed makes it with `makeFontFile`, which registers it too.

**The tests run on Windows as well as Linux**, in CI and wherever gitbin is developed, so a test must not assume Unix:

- A fake executable (wedge's mallet) is written with `faketool.Write`, never as a `#!/bin/sh` file by hand. Windows only
  runs a real program from an `.exe`, so there the fake is the test binary itself with the script beside it, run through
  Git for Windows' `sh`. A package that calls `faketool.Write` calls `faketool.Main()` first thing in its `TestMain`
  (see any `main_test.go`).
- A binary or shim is named as it is on disk: `exeName("fzf")`, not `"fzf"`. gitbin's shim names and discovered binary
  names carry `.exe` on Windows.
- A path a test expects is built with `filepath`, and a directory the host chooses (the user font dir) is asked for
  rather than spelled.

## Comments

No comment explains why code does what it does where a unit test can show it: the test is the explanation, and it fails
when the reasoning stops holding. A comment is only for what no test can show.

## Keeping this file current

Update this file whenever you make changes in these categories — do not wait to be asked:

- **Package added, removed, or renamed** → Project structure section
- **Manifest schema changes** → Manifest and disk layout section
- **Install/sync/tidy flow changes** → Key flows section
- **New or changed conventions** → Conventions or Print formatting section

Keep descriptions conceptual — architecture and intent, not function signatures. If you notice a discrepancy between
this file and the code, fix the file immediately.

Update `README.md` when user-visible behavior changes: new flags or subcommands, changed command syntax, new install
steps, or changed output format. README is user-facing; do not document internals there.

## Cross-compile

```sh
export CGO_ENABLED=0

GOOS=darwin  GOARCH=arm64 go build -o gitbin-darwin-arm64      ./cmd/gitbin
GOOS=linux   GOARCH=arm64 go build -o gitbin-linux-arm64       ./cmd/gitbin
GOOS=linux   GOARCH=amd64 go build -o gitbin-linux-amd64       ./cmd/gitbin
GOOS=windows GOARCH=arm64 go build -o gitbin-windows-arm64.exe ./cmd/gitbin
GOOS=windows GOARCH=amd64 go build -o gitbin-windows-amd64.exe ./cmd/gitbin
```

CI and GoReleaser explicitly set `CGO_ENABLED=0` for every target. Linux release binaries are fully static on both
architectures, with no libc dependency. Keep tests and release builds using the same cgo setting.

CI uses `ubuntu-latest`, `macos-latest` and `windows-latest` for the native x64/Apple Silicon jobs. Linux ARM64 uses
`ubuntu-26.04-arm`, and Windows ARM64 uses `windows-11-arm`, because these architectures have no standard floating
latest label. Linux releases remain fully static with `CGO_ENABLED=0`.

## Publishing

To cut a release: bump the version in `VERSION` and push to `main`.

The CI pipeline (`.github/workflows/pipeline.yaml`) runs: Version check (skips the rest if `v<VERSION>` already exists)
→ Validate (fmt) and Test (lint and tests, on every platform and architecture it ships for, each on its own runner) →
Release, which creates a GPG-signed tag `v<VERSION>` and runs `goreleaser release --clean` to build and publish
cross-platform binaries (linux and windows on amd64 and arm64, darwin on arm64) to a public GitHub release. Each archive
includes `LICENSE`; GoReleaser publishes `SHA256SUMS` and its detached GPG signature. Requires `GPG_PRIVATE_KEY` and
`GPG_PASSPHRASE` repository secrets. Never create the tag by hand — CI owns tagging, and pushing a `VERSION` bump is by
itself enough to publish a real public release within about a minute.

## Project structure

- `cmd/gitbin/` — entry point
- `docs/asset-variants.md` — why asset selection orders toolchain variants as it does (`msvc` before `gnu` on Windows,
  `gnu` before `musl` on Linux, `gnullvm` as a `gnu` spelling); update it when `toolPrefs` or `toolSpellings` changes
- `internal/cli/` — subcommands; `helpers.go` has shared shim-naming and confirm logic; `auth.go` is `auth
  login|status|logout [host]` (the token is read from the terminal or stdin, never argv, and kept only once the host's
  provider has taken it)
- `internal/config/` — manifest (JSON; golie's: `Sources`, `Extracts` and `Hosts`), settings (`config.toml`, whose
  unknown keys are warned of once on stderr and ignored, `registry_sources`), the registry (`registry.go`: every
  `*.toml` under `registry/`, each with only `pkg` and `host` tables — `[pkg.<name>]` with `source`, `descr`, optional
  `aliases`, optional `tag` (the tag template) and optional `pointer`, `[host."<h>"]` with `provider`;
  `parseRegistryFile` refuses any other key, a missing `source`, a `tag` that has not one `{version}`, a `pointer` that
  is not a file name, or a provider that is not `github`/`gitlab`, since the registry and gitbin change together;
  `LoadRegistry` merges the files into a `Registry` — a name's distinct sources in file order, the hosts the files agree
  on, and a `HostConflict` for each host they do not; `Registry.SpecFor(name, source)` is the entry's `Spec`, looked up
  live wherever a release is asked for, the zero `Spec` for a package the registry does not have), `tagtmpl.go`
  (`TagTemplate`: `Prefix`, `Format(version)`, `Parse(tag)` — the one place a tag template is read; the empty template
  is `v{version}` — and `Spec{Tag, Pointer}`, whose `Forms` are the templates tried in order: the registry's `tag`
  alone, or with none `v{version}` then `{version}`; `Match` says which form a tag is and `Describe` names them in
  errors), bare-name resolution (`CanonicalName`, `LookupSources`), the two name-matching primitives (`match.go`:
  `SameName`, `WordStartsWith`), semver, file locking
- `internal/provider/` — what gitbin asks of a release host, in **full sources** (`github.com/sharkdp/bat`,
  `gitlab.com/group/subgroup/project`; `SplitSource` gives host and path, a path of two or more components). The
  `Provider` interface and the shared `Release`, `Asset`, `BatchItem` and `BatchResult` types; `ReleaseFor` (the release
  a version asks of a source); the errors a lookup is read by (`ErrNotFound` and `ErrNoMatch` are _absent_, see
  `Absent`; a rate limit or any other is the host _failing_). `hosts.go`: `Hosts` answers which provider a host speaks,
  in this order — built in (`github.com` is GitHub, `gitlab.com` is GitLab), registry `[host]`, manifest `host`, then a
  **probe** (anonymous unless the host has a token file of its own, which only it is sent: GitLab's `GET
  /api/v4/projects/<url-encoded path>`, then GitHub Enterprise's `GET /api/v3/repos/<path>`, or `api.<tenant>.ghe.com`
  for a GHE.com tenant; `ProbeClient` is the injectable HTTP client). The first three are a **known host**; `Order()` is
  the fixed host order (`github.com`, `gitlab.com`, then the others by name) that decides only a pick's rows and what
  `-y` takes. A probe lasts for the run; `Remember` copies it into the manifest's `host` map only for a host something
  was just installed from, and never for a built-in or registry host. A host with a port is turned away (`ValidHost`);
  `ProbeUser` is the same probe by token (`GET /api/v4/user`, then `/api/v3/user`) for a host not yet known, as `auth
  login` makes it. `router.go`: `Router` is the one `Provider` the commands hold; it sends each call to the provider its
  source's host speaks, and a batch to each provider in one call; `Login` gives the provider and the user a token
  belongs to on a host. `pointer.go`: `ResolvePointer` (follows the spec's `pointer` asset, once). `lookup.go`: the
  lookups both providers share, over a `Finder` (the host's latest, a tag query by prefix, a release by tag): `Latest`,
  `Matching`, `LatestTag`, `NewestTag`, `Newest`, `LinePrefix`, and `NoTagMatch`, the error for a project whose latest
  is not one of the template's. `checksum.go`: the one `sha256sum`-format parser (`ParseChecksums`: `<hex>  <name>` and
  `<hex> *<name>`), `IsChecksumFile`, and `DigestChecksums` for a provider whose API gives digests. `provider.go` has
  `Spec` (config's), `ReleaseFor` (a version asked of a source: the latest, the tag the template makes of an exact
  version, or the newest of a line) and `ReleaseAt` (a tag as given, as sync has it from an update check), both of which
  follow the pointer; the providers do not.
- `internal/resolve/` — what a typed name means, shared by `add`, `info`, `download` and `find` (rules under **Name
  matching**): `Resolver.Resolve` gives an `Outcome` (matches in host order, the hosts that failed, every host's
  `HostResult`); `Resolver.Find` is the same for a reading command.
- `internal/gitlab/` — the GitLab provider, on GitLab's own Go client (`gitlab.com/gitlab-org/api/client-go`): any
  `host/group/.../project` (nested groups; the project id is the escaped path) on `https://<host>/api/v4` (`APIBase`, a
  var for tests). The client is given gitbin's HTTP client and sends no credentials of its own, with its retries off. A
  release's assets are its **links** (`release`): a name and a download URL, no size or digest; a name that is not a
  filename, or has no extension where the URL's does, is the URL's last part; image links and repeated names are left
  out. GitLab has no prerelease flag, so `config.IsPrerelease` on the tag decides, and `upcoming_release` ones are
  skipped by the latest and by a pin (an exact tag still names one). The latest is `releases/permalink/latest` (one
  request, a 302 to the release, followed), taken when it is not upcoming and its tag is one of the spec's template and
  names no prerelease (`provider.Latest`); otherwise the tag list is searched for the template's prefix
  (`repository/tags?search=^<prefix>`, client-go's `Tags.ListTags`, paged to `maxTagPages`) and the newest stable tag
  with a release is fetched. A 404 on the permalink is the project having no release; a rate limit or server error is
  the answer. A pin is the same tag query with its line in the prefix, and a release is fetched by tag. No release list
  is read. `Checksums` reads every release asset `IsChecksumFile` names (`checksums.txt`, `SHA256SUMS`) with the shared
  `sha256sum` parser. Batches run through a bounded pool (`workers`). Downloads are plain GETs of the link URL through
  the same client, so a token follows only to the link's own host; a final response that is HTML or lands on
  `/users/sign_in` is an error, never the asset. A link's name is its URL's last part only when that ends in a known
  file extension (`fileExts`). `provider.MatchAssets` picks the assets a download names: an exact name first, a glob
  only when none is.
- `internal/gh/` — the GitHub provider (`GitHub`, for github.com and GitHub Enterprise hosts): looking up, fetching and
  downloading releases, through `internal/ghapi`. A source is `host/owner/repo` and the host picks the API. A batch of
  update checks goes to GraphQL for github.com when there is a token, and otherwise, and for every other host, to one
  REST lookup per item through a bounded pool (`restWorkers`). The checks use `cache_ttl` as the age under which a kept
  answer is used without asking. A floating latest is `releases/latest` (one request: newest non-draft, non-prerelease),
  taken when its tag is one of the spec's template; otherwise the tags starting with the template's prefix are asked for
  by `git/matching-refs/tags/<prefix>` (paged to `maxTagPages`), and the newest stable one with a release is fetched by
  `releases/tags/<tag>` (`provider.Latest`). A pin is the same query with its line in the prefix. An exact tag is
  fetched as given. No release list is read. The GraphQL batch asks `latestRelease` for a floating item (and the REST
  tag query when that tag is not one of the spec's) and, for a pin, one `refs` query by the template's prefix and the
  line (two for the default spec, `v` and bare, the `v` form preferred; an explicit `tag` is one) (`extractTag`).
  `Checksums` is the API's asset `digest`.
- `internal/ghapi/` — every request to GitHub's API, through go-gh's HTTP client (`github.com/cli/go-gh/v2/pkg/api`),
  never the `gh` binary and never gh's config. The `...For(host)` calls go to a host's API (`APIBase`: github.com's, a
  GHE.com tenant's, or `<host>/api/v3`) with go-gh's `Host` option set to that host, so each host has its own client and
  its own token (`Token(host)`: `internal/token`, with the GitHub environment names). A token is optional: with none,
  REST goes out anonymously. `Host`, `APIHost`, `AuthToken` and `Transport` are always given, so go-gh resolves nothing
  from gh's own files; the `AuthToken` is a stand-in (`standIn`, "anonymous" or a hash of the token) that keeps go-gh
  from resolving one and its cache apart by token, and the real token is sent by the `internal/httpc` transport beneath
  it. GraphQL answers are cached for `cache_ttl` under `~/.gitbin/cache` (`store.HTTPCacheDir`) by go-gh. A 401 is
  `ErrAuthFailed` with the token's source named and `gitbin auth login <host>` suggested: there is no prompt and no
  retry. Asset downloads go through the asset's API URL with `Accept: application/octet-stream`. Errors are
  `ErrAuthFailed` (401), `*httpc.RateLimitError` (429, or 403 with the limit spent; it unwraps to `ErrRateLimited`),
  `ErrNotFound` (404), or the status and GitHub's message.
- `internal/httpc/` — what both providers share to talk to a host. `NewTransport` is one host's RoundTripper: it refuses
  requests while the host's limit is spent (a **gate**, per host, set by a 429, a rate-limit 403 or any answer with no
  requests remaining and a reset time, and cleared at the reset), sends the token as `Authorization: Bearer` only to the
  API's own authority (host and port; it removes any `Authorization` it was handed), and keeps `GET` answers under
  `~/.gitbin/cache/etag` to ask again with `If-None-Match`, answering a `304` from the kept body; an answer younger than
  the context's `WithTTL` is used without asking, replaying the pagination headers (`X-Next-Page`, `Link`, ...) and the
  ETag it kept with the body, and a download (`Accept: application/octet-stream`) is never kept. `CheckRedirect` strips
  `Authorization` from a redirect to another host and refuses one from https to http. `errors.go`: `ErrRateLimited`,
  `ErrAuthFailed`, `ErrNotFound`, `RateLimitError` (names the host, the reset time, and `gitbin auth login <host>` when
  no token was sent), `ResetTime` (`Retry-After`, GitHub's `X-RateLimit-Reset`, GitLab's `RateLimit-Reset`) and
  `StatusError`, which both providers read a failed response through.
- `internal/token/` — a host's token: `Lookup(host, provider)` is the first set environment variable for it (`EnvNames`:
  github.com `GH_TOKEN`, `GITHUB_TOKEN`; gitlab.com `GITLAB_TOKEN`; `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`
  only for the host `GH_HOST` names, as gh scopes them, since a registry or a probe can say any host speaks GitHub's
  API; every other host none; a provider of "" is a host not yet known, which gets either's), else the file
  `~/.gitbin/token/<host>` (`store.TokenDir`). `Save` writes the file 0600 in a 0700 directory by rename, `Remove`,
  `Hosts` lists the files. A host that cannot name a file (separators, a colon) is refused.
- `internal/fakegh/` — a fake GitHub API on `httptest` for tests: releases and assets (`releases/latest`,
  `releases/tags/<tag>`), tags (`git/matching-refs/tags/<prefix>`, the releases' and any `Tags` with no release), repo
  files and GraphQL, answered from what the test sets, with `Fail` (and `FailHeaders`, for a rate limit's or a
  redirect's) to inject an answer. `New` points `ghapi` at it with a token in `GH_TOKEN` (and clears the other token
  variables); it takes that token as a Bearer, `Open` lets a request with none through, GraphQL is never open, and
  releases carry an `ETag` and answer `304` (`NotModified` counts them). `Host(name)` is a GitHub Enterprise host on the
  same server, with its own releases, calls and `Fail`; it takes no token unless its `Token` is set, and every
  `Authorization` a server is sent is in `Auth`, which a test asserts empty or exactly its own. `Probe` stands in for
  the hosts a provider probe asks (`GitLab`, `GHE`, `Up`, `Status`, and `GitLabUser`/`GHEUser` for the token probe of
  `auth login`; a host it was not told of does not answer): install `Probe.Client()` as `provider.ProbeClient`.
- `internal/fakegitlab/` — the same for GitLab: releases per project (nested groups) whose assets are links to downloads
  from the same server (`Asset.Redirect` sends one elsewhere), `Upcoming` releases, extra `Links`, `Token`, `Open`,
  `Fail`/`FailHeaders`, `Auth`, `NotModified` and `Host(name)` for a self-managed host. `New` serves gitlab.com and
  points `gitlab.APIBase` at it. In `internal/cli` tests, `fakeAPI` starts one beside the fake GitHub (`fakeGL`), so no
  lookup of gitlab.com leaves the machine.
- `internal/asset/` — asset scoring/selection, extraction, binary/font discovery, name conflict resolution; `prompt.go`
  has shared selection-read helpers and `Unattended`; `template.go` is the `{version}`/`{os}`/`{arch}` templates of
  asset names and bin paths (`Templatize`, `MatchTemplate`)
- `golie/ui` (not in this repo; see **golie** below) — the single sink for all console output and prompts (deferred
  separators, styled lines, tables, confirm/select reads, `ErrSkip` sentinel). Imports no other internal package; color
  is injected via `SetColorResolver`. `Interactive()` gates anything that would otherwise prompt (e.g. the numbered pick
  between several matching hosts) on there being someone to answer — an isatty check on stdin by default, but
  overridable both ways: `SetInput` (tests) forces it true, the root `--non-interactive` flag forces it false. The flag
  exists because isatty alone can't distinguish a human running gitbin directly from a script shelling out to gitbin
  from inside its own interactive terminal — the child inherits that tty on stdin either way. `ReadSecret`
  (`golang.org/x/term`) reads one line without echoing it — for a token
- `internal/shim/` — where gitbin's shims live and what they may point at (bin, `vendor/wedge`, and the extract dir that
  marks a shim as gitbin's own); the stamping, and the guard that leaves a foreign file alone, are `golie/shim`
- `internal/store/` — `~/.gitbin/` path helpers (golie's `layout` for `config.toml` and `cache/`; `RegistryDir` is
  `registry/<source>/`); `BinDir` is what goes on PATH (gitbin itself plus package shims); `VendorDir` is what gitbin
  needs to work and deliberately does not — wedge's `mallet` under `vendor/wedge/` (`ShimDir`); `TokenDir`
  (`internal/token`'s) and `HTTPCacheDir` (`internal/httpc`'s)
- `internal/faketool/` — test support only: stands a shell script in for a real executable on every platform (see
  **After every code change**), and a local server in for a GitHub release page (`Release`)
- `internal/parallel/` — bounded worker pool used for parallel download+extract

## golie

What gitbin shares with goup lives in [golie](https://github.com/meop/golie), a separate module: `ui`, `vers` (pins and
comparison — `internal/config/semver.go` is only gitbin's names for it), `fetch`, `vendored`, `wedge`, `sig`, `shim`,
`upgrade`, `lock` and `home` — and the backend of a package manager itself: `manifest` (the manifest's format, its keys,
pin levels and shim names; `config.Manifest` / `config.PackageEntry` are aliases of it), `layout` (the directories under
`~/.gitbin`, which `internal/store` wraps), `journal` (commit and rollback; `cli/journal.go` keeps only the font undo
and gitbin's wrappers) and `tidy` (what is broken or orphaned and how it is removed; `cli/tidy.go` keeps the tables, the
confirms and the font sweep). goup keeps the same manifest and layout for its one package, so a change to any of these
is a change to both tools' state on disk. A change to any of those is made there, released there (bump its `VERSION`),
and taken here with `go get github.com/meop/golie@v<VERSION>`. Anything that is only gitbin's — GitHub's API
(`internal/ghapi`), asset selection, fonts, the registry, the commands and everything they print — stays here.

## Manifest and disk layout

Manifest lives at `~/.gitbin/manifest.json`. Each installed package entry records its pin, resolved version, the ordered
list of release `assets` selected, and flat `bin` (shim name → path) and/or `font` (user name → path) maps. A package
may carry bins, fonts, or both. It also records `bin_declined` / `font_declined` — the discovered artifacts the user did
**not** select. Selected + declined reconstruct the full set discovered at install time (`PackageEntry.DiscoveredBins` /
`DiscoveredFonts`), which is what `sync` compares against the freshly discovered set to decide carry-vs-reprompt (see
Sync flow). Without the declines, sync could not tell "user wanted a subset" from "the release gained new binaries" and
would reprompt on every run. Legacy entries written before declines were tracked have no `*_declined`, so their
reconstructed set is just the selected keys; such a package is reprompted once on the next sync, then stores its full
set. Multiple selected assets are **overlaid** into one extract dir in `assets` order (later wins on path collision), so
bins/fonts are tracked over the combined tree, not per asset — this supports releases split across assets (e.g.
llama.cpp's CUDA build, where the runtime DLLs ship in a separate `cudart-*` asset that must sit beside the binaries, or
a libs-only asset that contributes no binaries of its own). `assets` is kept so `sync` can re-download and re-overlay
the same set. Versioned installs use an `@` suffix as the key (`fzf@14`).

Extracted content lives under `~/.gitbin/extract/<key>/<version>/` (the overlaid assets, each without the one dir an
archive wraps itself in), beside `extract/<key>/version`, a pointer file naming that version relative to itself. Shims
are stamped through it (`extract/<key>/version/<bin>`), so a shim's target and bytes stay the same from release to
release, and wedge's shim reads the pointer when it runs. An op unpacks into `extract/<key>/.<version>.new`, places it
(beside a dir of that version already there, as `<version>+<n>`, never over it: a reinstall's old copy may be running)
and moves the version file (`golie/journal.Place`, `Point`); after the commit `golie/tidy.PruneInstall` clears the key's
dir of everything else, leaving what a running program holds for tidy. A pointer, not a symlink or a junction: Windows
hides from an elevated process (an administrator's ssh login) a link a user made, and a file reads the same everywhere.
Downloaded assets are cached under `~/.gitbin/download/`. Shims land in `~/.gitbin/bin/` (which should be on `PATH`).
Registry files are `~/.gitbin/registry/<source>/*.toml` (pulled) and any `*.toml` the user places under
`~/.gitbin/registry/`; `gitbin tidy` never touches them.

## Key flows

**Flow model** (mutating, multi-package commands — `add`, `sync`, `download`, `upgrade`): _here's what you asked for_
(resolve args, asking any questions needed to build up the work) → _here's what I'm going to do_ (a **gate table** +
confirm, the bail point) → _minimal details after_ (per-package child lines + a `✓ N` completion line). No "here's what
happened" summary table — the gate plus the child lines and `✓` count already show the work completed. At most two
tables per op, and the second appears only when a second decision round is actually needed (e.g. `add`'s shim gate,
skipped when a package has nothing to create). All prompting follows the first gate, so a command never opens cold with
a prompt; the lone exception is the numbered pick (`chooseSource`), which resolves _which_ of several hosts' projects a
name means before anything can be tabulated. The gate itself (preview table → dry-run bail → confirm) is the shared
`ui.Gate` (golie) — all four commands route through it rather than hand-rolling the table+confirm. **The `✓ N`
completion line always has a `✗ M failed` counterpart when anything failed** — a real report was one package's shim
create failing mid-run for an unrelated reason (a locked binary from a running process) while everything else installed
fine, and the run ended with only the `✓` line: no signal, several screens after the inline `✗ pkg: reason` line that
had already scrolled by, that anything was wrong. This is a normal build-tool/compiler pattern, not the close-proximity
duplication the app avoids elsewhere (see `internal/cli/upgrade.go`'s dropped "found asset" line, git history) — that
was two adjacent lines naming the same subject back to back; an inline `✗` at the moment of failure and a closing report
screens later serve different purposes (live feedback vs. an end-of-run summary you don't have to scroll for) and both
stay. Every command threads one `failedItems []ui.Failure` (`{Name, Reason}`) through its whole run alongside the
existing inline `ui.Fail` calls — same `err`/message, captured instead of only printed — and closes with golie's
`ui.Failures(noun, failedItems, args, pkgOf)` right after the `✓` line, rendering a `name`/`reason` table so the
failure's _reason_ is guaranteed to still be on screen even if the inline line already scrolled by. Where a single
package can rack up several sub-failures in one pass (`add`'s shim/font loop, `sync`'s bin/font carry-vs-reprompt loop),
only the _first_ reason is kept and one item is appended per _package_, not per sub-failure — same "one representative
error" rule `downloadAllAssets` already uses. `ui.Failures` is called at every early-return point too (`len(resolved) ==
0`, etc.), so a run that fails before ever reaching a `✓` line still reports what failed instead of exiting silent. It
is a step of its own, so it asks for its blank before it (none if it is the first output) and none after. The rows keep
the order the names were typed in (`pkgOf` says a pinned key, `rg@15`, is the package `rg` was typed as); a run over the
whole manifest has no names typed, and its rows are by name.

**Commit and rollback** — the manifest entry is the _commit point_ of every mutating op, and nothing partial is ever
recorded. A package is journalled (`internal/cli/journal.go`) as it mutates the filesystem: each extraction, shim stamp,
shim removal, font install and font uninstall is paired at the moment it happens with the undo that reverses it, the
extraction being the placing of the new version and the move of the version file, whose undos remove it and point back.
A shim's undo re-stamps it at the target it named when the undo was recorded, read from the shim itself. Succeed and the
entry is written; fail anywhere and the journal is rolled back newest-first and the entry left exactly as it was, so
`~/.gitbin` matches the manifest either way and the next run retries an untouched package rather than believing itself
done. Two ordering rules make this work and must not be relaxed: an undo is recorded _before_ the mutation it reverses
(`shim.Create` and `installFont` both clear the destination first, so a step that fails can already have destroyed what
it was replacing), and the version the version file left is deleted only _after_ the commit (every undo restores from
it); one a running binary keeps from deletion is left for tidy. Rollback deliberately runs past its own failures — the
step that resists undoing is usually the locked file that failed the op — and reports each one as a warning rather than
stranding the steps recorded before it. The bug this replaced: `gitbin up` run from inside pwsh found a pwsh update,
could not restamp `bin/pwsh.exe` because the running shell held it, and _still_ wrote the new version and asset list
while dropping the shim it had failed to re-point — a manifest naming a version that was not on disk, having forgotten a
shim that was, so the package vanished from `gitbin ls`, looked up to date to the next `gitbin up`, and read as an
orphan to `gitbin tidy`. `remove` and `tidy` destroy rather than replace, so they have nothing to roll back; they get
the same guarantee from ordering plus a strict commit instead (below).

**Asset selection** (`internal/asset/`) scores release assets by platform/arch/extension and auto-picks when
unambiguous; otherwise prompts (multi-select — a package may pull several assets to overlay). Nothing is filtered out by
name before scoring — `scoreAsset` scores every asset the release has and lets the scores sort out which one looks real;
`FindBins`'s post-extraction magic-byte check (below) is the actual verification that something is a binary, so a wrong
guess here just costs one wasted download and a clear "no binaries found" error, not a bad install. pkgName, OS alias,
and arch alias matching all go through one shared mechanism: `looseTokenize` segments an asset's name by trying every
one of `' '`/`-`/`_`/`.` _together_, and at each position greedily prefers the **longest** span (bounded by any of them)
that resolves to a known token — pkgName, a version/build number, or a platform/toolchain alias — only shrinking when
nothing longer matches, and falling back to a single plain ("extra") token when nothing matches at all. This is what
recovers a compound alias regardless of which delimiter happens to border it, in either direction:
`bottom_x86_64-pc-windows-msvc.zip` (`bottom`'s real release shape) recognizes `bottom` then `x86_64` whole even though
they're joined by `_` while the rest of the name uses `-`; `claude-win32_x64.zip` (claude-code's real shape) recognizes
`win32` and `x64` whole despite sitting between two _different_ delimiters (`-` on one side, `_` on the other) that no
single fixed split could isolate together; `x86_64-codex` and `x86_64_codex` both recognize `x86_64` whole regardless of
which delimiter borders it — the longer known token always wins over fragmenting it, no ambiguity to fall back on. Every
comparison against a known name (pkgName, an OS alias, an arch alias) also tolerates leading/trailing digits on the
candidate token (`tokenEquals`/`trimDigits`) — `win32`/`win64` trim to the `win` OS alias, `codex123` trims to pkgName
`codex`; digits in the _middle_ of a token are left alone, so `x86_64` isn't touched by this rule (it already matches as
a literal alias). One care point: the version/build check used inside this search (`isStrictVersionToken`) validates the
_entire_ candidate span, not just its first character — `looseTokenize` tries much longer spans than a token `Tokenize`
has already cleanly bounded, so a first-character-only check (`isVersionToken`, used elsewhere for hint-resolution on
already-bounded tokens) would let something like `1.0-darwin-amd64` pass as one giant "version" and silently swallow the
OS/arch tokens after it.

`SelectAssetAuto` deliberately keeps two scoring dimensions separate rather than folding everything into one number.
**`active`** (name+OS+arch+ext, each contributing exactly one point — flat on purpose, so no single dimension can
outweigh another) decides which tie an asset is in — only assets tied for the best `active` score are real contenders (a
checksum sidecar or source tarball loses outright and drops out entirely; that's not a legitimate alternative choice, so
it doesn't clutter "show more" either). Weighting OS/arch match _strength_ directly into `active` would let a same-repo
sibling with a better-spelled arch alias (`amd64` vs `x86_64`) outscore and completely exclude the real binary from the
list — worse than a tie, since the real binary would never even appear as a choice. If every candidate scores exactly 0
— pkgName didn't match and nothing suggests a platform, archive, or binary either — `SelectAssetAuto` returns
`ErrNoCompatibleAsset` (same as an empty release) instead of dumping the whole asset list on the user; a monorepo
release can ship 150+ assets, and a wall of undifferentiated names isn't a real choice, it's gitbin's heuristics coming
up empty. Everything else is a tie-break, never a bucket decision: **`other`** (`scoreAsset`'s `extra` field) counts
_distinct_ leftover asset-name words that account for neither pkgName, a version, nor a known platform alias, so
`codex-x86_64-...` (zero extra words) sorts before `codex-app-server-...` (two: `app`, `server`) — the fix for
openai/codex's real monorepo release, which ships several tools under one repo (`codex-app-server-...`,
`codex-code-mode-host-...`) all containing pkgName as a token; that tie in `active` is real, so all such siblings stay
visible together requiring a choice, and `other` just orders them sensibly rather than losing to an arbitrary
alphabetical tie-break. Repeats of the same leftover word only count once (`codex-foo-foo-...` costs 1, not 2).
**`aliasWeight`** (`osWeight`+`archWeight`, from `osNames`/`archNames`' preference-ordered alias lists — e.g. `darwin` >
`macos` > `mac` > `osx`) breaks ties by canonical spelling — `tool-linux-amd64.tar.gz` sorts before an equally-valid
`tool-linux-x64.tar.gz`, but both stay visible in `Compatible` rather than one silently winning outright. The long list
(`Hidden`) sorts by `active` bucket first, then **`wrongCount`** (`osWrong`+`archWrong` — every _non-host_ OS/arch key's
weighted score, not just how many), then `other`, so a near-miss outranks something more confidently for a different
platform entirely. `ExtractPackage` classifies an asset's suffix into a codec (`""`/`gz`/`bz2`/`xz`/`zst`) and whether
it's a tar container in one pass — a codec can appear bare (`tool.gz`, shfmt/jq-style, no tar wrapper) or tar-wrapped
(`tool.tar.gz`/`tool.tgz`); `.zip`/`.7z` are self-contained container readers with no codec concept. Anything that isn't
a container is copied through as a single file (decompressed first if a codec was detected) under its own name minus
that codec's suffix — a genuinely bare binary and a format gitbin can't decode are treated identically here, since
nothing downstream needs the distinction until `FindBins` checks the real content. The chosen assets are overlaid into
one extract dir (later wins on collision), then `FindBins` discovers **every** executable **once across the combined
tree** by the host's format (ELF magic on Linux, Mach-O on macOS, `.exe` suffix on Windows; shared libraries
`.so`/`.dylib` excluded). `FindBins` is **pure discovery** — no name filter, so nothing is dropped. Ranking happens at
selection: `SelectBins` mirrors asset selection's compatible/hidden split — bins whose name contains the package-name
**stem** (the leading run of letters/digits, stopping at the first separator — `llama.cpp` → `llama`, `ast-grep` →
`ast`, `s5cmd` → `s5cmd`) form the short list, the rest (e.g. `rpc-server`) sit behind a **"show more"** entry (when
none match the stem, all are shown, no "show more"). One difference from assets: the bin multi-select defaults to
**empty = all** of the short list (you usually want every related binary, unlike picking one asset). The selected bins
get optional renames; proposed shim names and font user-given names are checked against all other installed packages;
conflicts are mandatory renames, non-conflicts are optional. `SelectBins` / `SelectFonts` are **fresh selection only** —
0 → none, 1 → auto, multiple → prompt; they hold no carry-over logic. Deciding whether a prior selection can be reused
is the caller's job (`sync`, by comparing the full discovered set), so whenever these prompt the user is genuinely
asked. The shared `selectAndNameBins` / `selectAndNameFonts` (in `cli/helpers.go`) wrap select + name into the one fresh
flow used by both `add` and `sync`'s reprompt path, and return the **declined** keys (discovered minus selected) for the
manifest.

**Tag templates and lookups** — what a project's tags look like is the registry's `tag`, not code (`config.TagTemplate`,
`Registry.SpecFor`). With no `tag` the spec has two forms, `v{version}` and then `{version}` (`Spec.Forms`), and every
lookup tries them in that order, so a bare-tagged project needs no entry; an explicit `tag` is the one form. A release
is found only by a direct endpoint or a prefix-matched tag query: the host's latest when its tag is one of the spec's
(`provider.Latest`), else for each form the newest stable tag with the form's prefix that has a release (`v` for the
first; for the bare form no literal prefix, so all tags, up to the page cap, filtered by `Parse`); an exact pin is
`Format(version)` fetched by tag, the bare tag when the `v` one is a 404; a major/minor pin is the form's prefix plus
`<major>` or `<major>.<minor>` with no trailing dot (`LinePrefix`, so a tag that is only the line, `v14`, is found), the
best tag that `Parse`s and `Matches` (which drops `v140.0.0` and `v14.10.0`), fetched by tag, the next one if that tag
has no release. A latest that is not one of the spec's and finds no tag that is, fails with `provider.NoTagMatch`, which
names both forms for the default and the entry that would fit. A tag is a version only if what is between the template's
text is one (`Parse`). The `Spec` is looked up live at add, sync, outdated and info time and passed down with the
source; nothing is kept in the manifest.

**Asset and bin templates** — what the manifest keeps of the choices (`assets`, `bin`, `bin_declined` strings, no schema
change) is `asset.Templatize` of them: the release's version as it is in the name (after any `v`), and the host's os and
arch as the matcher knows them, as `{version}`, `{os}`, `{arch}`, only when `MatchTemplate` gives the name back. The
version is that of the tag the assets hang off (`Release.DownloadTag`), so a pointer hop is no obstacle. Sync expands
them for the new release (`resolvePriorAsset`, `expandBinKeys`), where `{os}` and `{arch}` are any spelling the matcher
knows for the host, in any case. A string with no placeholder is an older manifest's, and is found by hint. Templates
are never printed: output shows the file a template names (`asset.Shown`, by the release's downloads, else the host's
usual spelling). `selectAndNameBins` keeps each executable's file name as its shim name unless the user renames it at
the prompt.

**Unattended** — `asset.Unattended` is no terminal or `--non-interactive` (`!ui.Interactive()`); `--yes` is not part of
it, and answers only yes/no confirmations (`ui.Confirm`): with a terminal every asset, bin, font and rename picker is
still shown, and `add` still confirms the asset. Unattended, every `asset` prompt takes its automatic answer or fails
naming the package and the candidates, so no command waits on stdin it cannot get an answer from. The automatic answer
is only where there is no choice: an asset that was picked or the only compatible one, a single executable or font, and
what `sync` carries over from the manifest. Several assets that fit, more than one executable (even ones named for the
package), more than one font, or a shim or font name taken, are errors.

**Version pinning** (`config.ParseConstraint`/`Constraint.Matches`, `gh.GetReleaseByTag`) accepts either a bare version
(`14`, `14.1`, `14.1.0`) or a full literal release tag (`bun-v1.2.3.4`, `b1234`) as pin input — `ParseConstraint` strips
any leading junk via `version.SplitJunk`, not just a `v` prefix, so typing the project's actual tag works too. A
major/minor pin (`FindLatestMatching`) takes the tags of its line from a prefix query and numeric-compares via
`Constraint.Matches` (also junk-tolerant). Each manifest entry records its release's tag as the repo spells it (`tag`),
and renew fetches that tag; an entry from before tags were recorded is found by its version and gets its tag then. An
exact pin (3+ dot components) looks up one release (`GetReleaseByTag`): the tag is the template's `Format` of the
version (`v1.2.3`, `rust-v1.2.3` (codex), `bun-v1.2.3`, `jq-1.8.1`), and a real tag passed on (sync re-fetching the
latest it found) is used as given. **Pre-releases**: a tag with a pre-release part after its version (`-rc.1`,
`config.IsPrerelease`) is skipped by every major/minor pin, whether or not GitHub flags the release, and floating
follows GitHub's latest, which is never a flagged pre-release; only an exact pin (a full version like `3.18.0-rc.1`, or
the tag itself) names one. `config.CompareVersions` and `config.Matches` (does a tag satisfy a pin) are gitbin's own, in
semver precedence (a release above its pre-releases, `rc.2` above `rc.1`, build metadata ignored), so `sync` moves from
`3.18.0-rc.2` to `3.18.0`; golie keeps only pin parsing and junk-stripping, which its `manifest` and `layout` build on.

**Name matching** — a typed term is put to a name one of two ways, and which depends only on what the command does. The
rule is wut's (`docs/COMMANDS.md` there) so a name behaves the same in both tools. A command that **acts** (`add`,
`remove`, `sync`, `info`) takes a name **whole**: `config.CanonicalName` resolves it to the manifest's or registry's key
when it is that key or one of the entry's `aliases` (`SameName` — case aside, nothing else normalised, so two spellings
of a name are two aliases), and leaves anything else unchanged for the caller to report or search. An alias is another
way to _say_ a name, never a name to install under: add, remove and sync all canonicalise first (`canonicalKey` carries
a `@pin` across), so the manifest, the shims and every later command only ever see the key. A command that **reads**
(`find`, `list`, `outdated`) takes the **start of a word** (`WordStartsWith`: a word is what sits between anything that
is not a letter or digit; never the middle or end of one, never a substring), and reads wider than a name —
`findExtracts` puts a term to installed keys and their aliases, `registryFound` to a registry entry's key, aliases,
`owner/repo` and `descr`. Reading is wider on purpose: it is where a half remembered name becomes the one to act with.
Do not add a third comparison; a new filter uses one of the two.

**Resolving a name to a source** (`internal/resolve`, driven by `chooseSource` in `cli/source.go`; `add`, `info` and
`download` act on it, `find` only lists it). Nothing is searched and nothing is guessed: what the registry says needs no
lookup, and anything else asks the hosts for that exact path.

- A **bare name** is the registry's, the manifest's or a built-in's (`gh`), whole or as an alias, and is never looked up
  remotely. An unknown one is skipped with guidance to give a slashed name. What is installed or built in is one source;
  the registry gives one match per distinct source its files list for the name (identical duplicates collapse), in host
  order, so a name two files disagree on is the same numbered pick (and `-y`) as any other.
- A **slashed name** whose first component is a known host is a **full path**: a registry `source` it equals exactly
  (the registry's key is then the name), or else that project on that host, taken as given; the release fetch is what
  says whether it exists. A first component with a **dot** that is not known is probed with the rest as the project: if
  a provider answers, it is a host (for this run); if not, the name is a project path, and when it then matches nothing
  the skip message says the probe found no supported provider there. A dot alone cannot decide, since repository and
  group names have dots (`vercel/next.js`). A first component with a **port** is refused.
- Any other slashed name is **`org/project`** (or a longer path of groups): first the registry entries whose path is
  exactly it, on any host, in host order; if none, that exact path on **every known host** (`Hosts.Order()`), in
  parallel, each lookup asking for a release the request (version pin included) matches. A host is `Found`, `Absent`
  (not there, or no release matches) or `Failed` (rate limit, network, server error: not an answer). A project on both
  github.com and gitlab.com is a pick. GitHub's projects are exactly `owner/repo`, so a longer path is absent without a
  request.
- **One match** goes to the normal intro gate. **Several** are a numbered pick (the same prompt every pick uses), rows
  in host order; `-y` takes the first row, **unless a host ahead of it failed** (`Outcome.FailedAhead`), when the row it
  would take is unknown and the name is skipped with a message. With nobody to ask and no `-y`, the name is skipped too.
  **No match** skips that name and the rest go on. A failed host is shown as failed beside the matches (or, with none,
  in the skip message under "could not be checked on"), never folded into "not found".
- A host two registry files give different providers is **unusable**: `Hosts.Known` and `Order` leave it out (even if
  the manifest states it), it is never probed, and any use (`Hosts.Provider`, a full path on it, a bare name whose only
  sources are on it) fails with the `HostConflict`, which names the host, the providers and the files. A bare name with
  another usable source keeps that one. github.com and gitlab.com are built in and never in conflict.
- The package name is the registry's key when it has one, else the project's last path component. `add` records the full
  source; once the install is whole it also records a **probed** host's provider in the manifest's `host` map
  (`Hosts.Remember`). A probe during `find`, or for a host nothing is installed from, is not kept. `remove` and `tidy`
  drop a `host` entry no source is on (golie's `RemoveExtract`, `tidy.PruneOrphanHosts`); `tidy` also drops one the
  registry now states (`Registry.Hosts`), and keeps one the registry's files disagree on.
- `find` with a slashed name uses the same rules and lists: the registry's matches as the usual table, else one row per
  host looked up with `found <version>`, `absent`, `failed: <reason>` or `unsupported`. `find` with a bare term is still
  the registry's word-start match, and a term that finds nothing is just that: there is no fallback search.

`find`'s table grows an `aliases` column when any matched entry has one, so the names `add` will take are in view.

**Add** — per arg: resolve source (`chooseSource`; a pick fires only when several hosts have the project) and fetch
release → **intro gate table** (name/version/pin/source) + confirm, so the user can bail before any asset prompt or
download is spent. Only after opt-in: select asset(s) per package — always via the interactive prompt, even when
`SelectAssetAuto` finds an unambiguous top score (`add.go` clears `AssetCandidates.Chosen` back into a one-item
`Compatible` list before prompting); a first-time install is exactly when a wrong auto-pick is most consequential and
least likely to be noticed, so scoring confidence narrows the list, it never skips confirming it. A skipped package
drops out → flat parallel download (every chosen asset across every ready package in one numParallel-wide pool, not
nested per-package) + per-package parallel overlay-extract → per result: select and name bins and/or fonts discovered
across the combined extract (with conflict detection) → **shim gate table** (name/version/artifact/target) + confirm →
create shims + install fonts → write manifest, per package, only for packages where all of that succeeded (a failed one
is rolled back to whatever was installed before it — nothing, on a first add). The asset isn't chosen until after the
intro gate, so that table has no asset column. Bins and fonts are discovered over the whole overlay, so one package can
carry both even when they came from different assets.

**Sync** — batch version check → **slim outdated gate table** (name/version/update/pin/source) → confirm (the user can
bail before any release fetch or download is spent). Only after opt-in does it prompt: per package, fetch release and
re-resolve the stored asset set **all-or-nothing** by hint — if every stored asset still maps to a single, distinct
asset in the new release (`resolvePriorAssets`: a stored name is a template, `asset.MatchTemplate`, which names the
asset by the new version and this host; a name with no placeholder, as an older manifest has, is found by
`asset.ResolveByHint`, hint-only, no scoring guess), the prior selection carries over silently. Matching tolerates
exactly one token differing by a version/build bump (`llama-b1234-...` → `llama-b1245-...`, or a bare `0.1.0` → `0.2.0`)
— same leading/trailing junk either side of the digits (`version.SplitJunk`), order-independent across the rest of the
tokens — but only when that new digit run is actually the release's own version; a differing token that doesn't land on
the release's version is a packaging inconsistency, not a bump, and is rejected like any other mismatch. The moment the
mapping breaks (an asset renamed, gone, now ambiguous, bumped to some other version, or two collapsing onto one) the
whole set is discarded and the package falls back to add's fresh multi-select over the full candidate list (a skipped
package drops out) → flat parallel download (every chosen asset across every ready package in one numParallel-wide pool,
not nested per-package) + per-package parallel overlay-extract → **bins and fonts carry-vs-reprompt by full discovered
set**: compare the freshly discovered bin (resp. font) keys against `PackageEntry.DiscoveredBins`/`DiscoveredFonts`
(selected + declined from the manifest), tolerating a casing-only rename on either side (`sameKeySetFold`,
`cli/helpers.go`) — a release re-casing a file (e.g. `...regular.ttf` → `...Regular.ttf`) shouldn't force a reprompt for
bins or fonts alike. Identical aside from case → layout unchanged, so the prior selection and shim/font names carry over
**silently** (nothing the user chose changed; shims are merely re-pointed at the new version — silence is correct _only_
here); since bin/font paths are case-sensitive on disk, the stored `bin`/`font`/`bin_declined`/`font_declined` paths are
still silently re-pointed at the newly discovered casing. Any other difference (a real rename, extension change, or
membership change) → the package is reprompted from scratch via the shared `selectAndNameBins` / `selectAndNameFonts` —
the same fresh flow `add` uses, **including the rename prompt**; no prior shim/font name is ever reused silently once we
reprompt. → write manifest (selected `bin`/`font` **and** `bin_declined`/`font_declined`) for each package that fully
succeeded, rolling back and leaving the entry untouched for each that did not → per-package `bin`/`font` child lines and
a `✓ updated N` completion line. The gate table is built from the version check alone, so it precedes all prompting. No
"here's what happened" summary table — the gate (preview) plus the per-package child lines and the `✓` count are enough
to show the work completed.

**Upgrade** — no-arg; upgrades **gitbin and nothing else**. A current one prints a single line (`gitbin is up to date`);
an outdated one goes through the same **gate table** (name/version/update) + confirm as every other mutating command,
then one install and a `✓ upgraded gitbin to <version>` line. Because it takes no args, it has no per-argument info
lines (`already added` etc.); those belong only to the arg-taking commands. It asks GitHub only for plain pages and
release downloads — never the API (`golie/upgrade`): the newest release is read from where `releases/latest` redirects,
and the archive is checked against that release's own `SHA256SUMS`, and that against its signature by the meop release
key, before the running binary is replaced. So `upgrade` takes no `GH` option, has no `--skip-hash-check`, and works
with no token, which is when a broken gitbin most needs to replace itself. Only the gitbin in `~/.gitbin/bin`, where the
install script puts it, is replaced, reached directly or through a symlink. One that runs from anywhere else — a package
manager's, `go install`'s, a build — was put there by something else, which is what upgrades it: it is refused in one
line with no failure table (`✗ gitbin: cannot upgrade itself, running from <path>`, off `golie/upgrade`'s `Check`),
before the release page is asked anything. Only `upgrade` depends on where gitbin runs from: `add gitbin`, `sync gitbin`
and `remove gitbin` are always refused, each of its own verb (`✗ gitbin: cannot add itself`) rather than of operating on
itself at all: gitbin is never one of its own installed packages, but what leaves the install alone is not refused —
`info gitbin` and `download gitbin` only read its releases, and `upgrade` is the one command about gitbin. Every one of
these refusals is a failure, not an info line: the command was asked for something it will not do, so the run exits
non-zero. Named beside other packages, gitbin is a failed item like any other (`refuseItself`) and the rest go on; named
alone, the `✗` line is the whole run and no failed table follows it, since the table exists to keep a reason on screen
after other packages' output, and here there is none, since gitbin is never one of its own packages. Everything else
such a gitbin does is unchanged: its state is still `~/.gitbin` and its shims still go in `~/.gitbin/bin`, it is only
not in there itself.

A vendored `gh` and wedge's `mallet` were once components here, alongside gitbin, and that was the bug: someone typing
`gitbin upgrade` means _upgrade gitbin_, and being asked whether to also move tools they never chose to install —
gitbin's own internals — is a question with no meaningful answer. wedge is vendored instead, and moved by `pull`
(**Vendored toolchain**, below), so upgrade has exactly one subject and no fan-out: no `parallel.Run` pool, no `✓ N
component(s)` aggregate. If a second self-managed component ever genuinely belongs to the user rather than to gitbin,
restore the multi-item shape then — do not restore it for the vendored tools.

**Vendored toolchain** — wedge's `mallet` and templates are vendored at their **latest** release, never pinned: a pin
had to be bumped for every fix, and its releases move often. Its release is described in golie (`golie/wedge`) and kept
by `golie/vendored`. Two calls, and the line between them is the design: **`Ensure` never goes looking for a newer
release.** Every command that needs it calls `internal/cli.syncWedge`, which uses whatever is in the vendor dir — no
network, no hash — fetching the latest only where there is none (a new machine, a removed dir), and then saying so in
the same `asset fetching` line any download gets. **`gitbin pull` is the one command that moves it** (`refreshWedge`):
the user runs it to mean "go and get what's new", and it prints one line for wedge, then one per registry source: a
label first (`vendor - wedge`, golie's `vendored.Label`; `registry - github.com/meop/gitbin-config`,
`config.RegistryLabel`, the source whole), the detail in brackets, and no blank line between them. Each line is golie's
`vendored.Said`, never gitbin's own wording, so every tool that vendors one reports a refresh the same way, and a
download says the same label (`vendor - wedge: asset fetching [...]`). `doctor` names it the same, through golie's
`doctor` package, with the version it holds (`present [0.9.1]`); a registry source's version is a short digest of its
files' git hashes. `config.fetchAndCacheRegistry` asks GitHub first for the root listing of the repository and takes
every `*.toml` in it (not those in subdirectories), downloads each, with the same `asset fetching` line, only when its
hash differs from the copy here's, checks each parses, and only then writes them into `registry/<source>/` and deletes
the cached files that are no longer upstream; one bad file fails the source and changes nothing. A tool updated behind a
command the user ran for something else is exactly what this replaced. Nothing is used before it is checked: the archive
against the release's `SHA256SUMS`, and that against its detached signature by the meop release key built into golie
(`golie/sig`). A release that fails leaves what was there. The directory ends up holding the release's files, a
`.version` written last (so a dir caught halfway reads as holding nothing, and is fetched again), and nothing else. A
wedge pull does not restamp shims — that is `gitbin renew`, by the user's choice — and `pull` says so when wedge moved.
A dry run skips the mallet sync entirely — the vendored toolchain isn't the change being previewed, and vendoring it to
preview something else would be a real write. Never add it to `upgrade`, and never have `Ensure` look for a newer
release. GitHub itself is reached through `internal/ghapi`, never a vendored `gh`.

**Remove** — per arg: look up the installed manifest entry (`not installed` for a miss) → **gate table**
(name/version/pin/source/assets) via the shared `ui.Gate`, same as add/sync/download/upgrade (dry-run shows the same
table, not a bespoke text listing). Only after opt-in: delete each package's shims, then its fonts, then its extract
dir, and only then drop its manifest entry — all local filesystem work, so this stays a plain sequential loop (no
`parallel.Run`; there's no network I/O to overlap) — then a single `✓ uninstalled N package(s)` line, not a `✓` per
package. Nothing here can be rolled back, so that order _is_ the safety: a shim that will not delete (a binary the
running shell holds open) is a package failure, not a warning, and leaves the package fully described in the manifest —
extract dir and all — so the retry that finishes the job has everything it needs. Dropping the entry there would strand
the shim as an orphan only tidy could name.

**Tidy** — removes broken installs (manifest entries whose extract or shims are missing), orphaned bin shims (files in
`bin/` with no manifest entry), orphaned extracts, and orphaned cached downloads. Tidy does NOT scan the user font
directory or Windows font registry for untracked fonts — fonts installed by other tools are not gitbin's responsibility.
Its removals commit the same way remove's do: an artifact that will not delete keeps its manifest entry rather than
being forgotten with the file still there, which for fonts would be permanent (nothing ever rescans for untracked ones)
and for bins would merely defer the problem to the next run.

## Print formatting

All output and prompts go through `internal/ui`, which uses **deferred separators**. This is what makes spacing robust —
most of the old footguns no longer exist.

### Line spacing

A blank line means the run has moved to the next step of its flow. Nothing else gets one.

- Exactly one blank line before every prompt: never none, never two.
- A prompt, the answer typed to it, and the output that answer lets through are one step: the output starts on the line
  right below the answer.
- Lines of one kind in a row (downloads, bins found, refresh lines, a script's output) run tight: no blank between them,
  none after them.
- A step never ends itself with a blank line; the step after it asks for one.
- `-y` answers a confirmation without showing it; the prompt's blank line still comes, where the prompt would have been.

The rule is the same, word for word, in golie, gitbin, goup, shire, wut and wut-config.

Here: everything prints through golie's `ui`, with no wrapper of gitbin's between, and the root command hands it what
`--yes`, `--dry-run`, `--verbose` and the name flags set. The steps are the ones in **Flow model**: what was asked for,
the gate (its table, then its confirm), the work (downloads, sync's bins and fonts found, shims, the `✓` line that
closes it), and what failed (the failed table); each item's block in a per-item listing (`find`, `info`) is one too.

### How

- `ui.Break()` _requests_ a blank line; the blank is only emitted immediately before the next real output. It is
  idempotent and self-guarding: no leading blank (a Break before any output is a no-op), no double blank (consecutive
  Breaks collapse), no trailing blank (a Break with nothing after it never prints).
- Because of this, you can call `ui.Break()` at the **top of any per-item loop** unconditionally — even iterations that
  print nothing are safe (no stray or double blank). This is the normal way to blank-separate per-package blocks;
  `info`/`find` do it.
- A per-package loop that may prompt (`add`/`sync`/`download`'s asset picks, and their bins and fonts) calls
  `ui.StepEnd()` at the top instead, and once more before the downloads: after an answer, the next package (or the
  downloads) is a new step and starts after a blank, while packages that ask nothing stay one tight block. A confirm's
  answer does not count, since what it lets through is its own step.
- Blank lines appear only where code calls `Break()`. There is no "Enter provides separation" reset to manage anymore.
- **Prompts**: `ui.Prompt(body)` asks for a prompt's blank (`Break`), and so does every `ui.Menu`, so a menu shown again
  inside one prompt ("show more") gets its own. Do **not** hand-roll prompt spacing with `Break()` at call sites — route
  through `Prompt`. Download/install progress is part of the work it serves: `downloadAllAssets`
  (`internal/cli/helpers.go`, shared by `add`/`sync`/`download`) ends without a `Break()`, and whatever starts a new
  step after it (a prompt, a gate table) brings its own blank.
- **Dry run always leaves a closing message**: a bare preview table followed by silence is indistinguishable from a
  hang, so every dry-run bail says `ui.PreviewMsg` ("dry run, no changes made", worded once in golie) after a `Break`,
  instead of just returning. This is `ui.Gate` (covers add/sync/download/upgrade/remove), which tidy's per-category
  preview tables go through too. `tidy --all`'s dry-run path is the one exception — it already prints a more specific
  message naming the directory that would be removed, so it doesn't also need the generic one.
- **Confirm**: `ui.Confirm` asks for its blank before the question and none after. Under `--yes` (`ui.SetAssumeYes`)
  there is no confirm line, so `Confirm` asks for the blank itself.
- Output styling: `Out` (plain), `Warn`/`Fail`/`Pass` (role-prefixed, colored via the injected resolver), `Table`
  (renders as one Break-separated block — output, not a prompt, so leading `Break` only). `cli` calls them directly;
  color comes from the resolver set in `initCommand` (`colorfn`, in `color.go`), so no helper takes the settings to
  print. `-v` turns on golie's `ui.Verbose`, which writes to stderr what gitbin does on its own: the vendored mallet's
  checks and installs (`golie/vendored`). The `"info"` color role still exists and is used as a `Table` column colorizer
  (`list`, `remove`), but there is no `ui.Info` primitive — it was removed and this doc previously kept referencing it
  after the fact.
- **Names mode prints names and nothing else**: `--long-names` / `--short-names` (`list`, `outdated`, `find`) are output
  for a script, so `ui.Out`, `ui.Warn` and `ui.Pass` are silent under them (`ui.SetNames`, set by the root command) the
  way they are under `-q`, and `ui.Names` writes the names. An empty result is empty output — never `no packages
  installed`, which a script would have to recognise by its wording (wut reads `gitbin list --long-names` this way).
  Errors still print.
- **Per-package info output is flat and self-describing**: every per-package info line — both the outcome lines
  (`already added`, `not installed`, `fixed at …`) and the report/progress lines (`%s: bin found [%s]`, `%s: font found
  [%s]`, `%s: asset fetching [%s]…`) — uses plain `ui.Out` (uncolored, no prefix), with the package name inlined and the
  subject bracketed. Every one of these follows the same `<subject> <verb> [<name>]` shape (`bin found`, `font found`,
  `asset fetching`) rather than leading with the verb, so a scan down the left edge groups by subject. `bin found` and
  `font found` name what the package is used by (a shim name, a font name: the `target` column of add's table), and only
  `sync` prints them, after the package is done: `add` shows the same in its table before `create … [y/n]`. An asset
  already present in the download cache prints **nothing** and is silently skipped straight to extraction — the absence
  of a `asset fetching` line for it is itself the signal, and printing one anyway is noise that scales with cache-hit
  rate (the common case: most requested assets are usually already cached), burying the few `asset fetching` lines that
  are actually worth watching. There is **no** decorated `›` "child" info level: those lines floated confusingly between
  `add`'s two gates (no clear parent to nest under), so the info level is a single flat top-level print with clear
  wording. Only errors (`ui.Fail`, `✗`) and summaries (`ui.Pass`, `✓`) carry a mark, at any level.
- Prompts: all of them — the `asset` selection/rename menus, the source pick — run their interaction inside a
  `ui.Prompt` closure (`ui.Confirm` brackets itself the same way) and render their header + numbered items via
  `ui.Menu(label, header, items)`. `Menu`'s `label` (a package name, threaded in by callers) prefixes the header
  (`"<pkg>: choose bin(s)"`, `"<pkg>: bin conflicts — …"`) so a prompt that interrupts the tight per-result loops names
  its package; pass `""` where a preceding context line already identifies it. Both the single-asset prompt
  (`PromptFromCandidates`/`PromptSelect`) and the multi-asset prompt (`PromptAssetsMulti`) take a `label`: every asset
  prompt now runs after its command's intro gate with no preceding context line, so each passes the package name to
  render `"<pkg>: choose asset"` / `"<pkg>: choose asset(s)"`. Auto-select / auto-resolve paths return **before** the
  `Prompt` call, so non-prompting packages stay tight. For multi-step prompts (rename, asset show-more) the whole
  interaction lives in one `Prompt` body; a menu shown again there brings its own blank, since `Menu` asks for one.
- Per-package messages inline the name (e.g., `"%s installed"`, `"%s: bin found [%s]"`) — no per-result title line in
  the final install/sync/download output loops.
- golie's `ui/ui_test.go` has golden tests asserting exact blank-line placement (loops, empty iterations, post-prompt
  separation, tables). Add to them when changing spacing behavior.

## Testing on a real host

CI runs the tests on Linux and Windows on x86_64 and arm64, and macOS on arm64. To run them on a machine of your own
over ssh:

- Windows: build the test binary anywhere (`GOOS=windows go test -c -o <pkg>.test.exe ./<pkg>/`), copy it over and run
  it there with Git for Windows' `bin` on PATH, for the fake tools. In PowerShell, quote a test flag whole
  (`'-test.v=true'`): PowerShell splits a bare `-test.v` at its dot.
- macOS and Windows fold the case of file names: a test that makes two names differing only by case (or a link from one
  to the other) cannot run there, so test the behavior the folding causes instead.
- In a Windows ssh login, OpenSSH's own tools (`ssh`, `ssh-keygen`) can lose their output: run what uses them from the
  desktop session.

## Conventions

- Putting a package back fresh is `renew`, an op of its own, not a `--reinstall` flag on `add` and `sync`: wanting every
  package fresh without moving any is as common as moving them, and a flag hid it inside another op. `renew` is sync's
  flow aimed at the release each package already has, so the choices made at add carry over, and a `fixed` pin, which
  holds back a sync, does not hold back a renew. `--force` (`add`, `sync`, `renew`; `addForceFlag`) is the only way a
  shim replaces a file in `~/.gitbin/bin` that `shim.IsShim` does not say gitbin stamped, the one destructive thing any
  of them can do
- One thing, one op or flag: never an op and a flag that do the same, and never two flags for one thing
- A flag is one thing to ask for, means the same on every command that has it, and is the same flag in goup when goup
  has it. Do not copy a flag from another tool because it is there: take what is cleanest, and change both tools
  together
- All GitHub interaction goes through `internal/ghapi`, on go-gh's API client with gitbin's own token, and all GitLab
  interaction through `internal/gitlab`, on GitLab's Go client: never the `gh` or `glab` binary, a vendored copy of
  either, or their login. A token is optional and is never prompted for by a command: `auth login` is the one place one
  is asked for. A token goes to the host it is for and to no other (`internal/httpc`: Bearer, only to the API's
  authority, stripped on a redirect elsewhere), and probes are anonymous apart from `auth login`'s own; a test of a new
  host call asserts the fake host saw no `Authorization`, or exactly its own token
- A checksum is the provider's to supply: `Provider.Checksums` gives the SHA256 of each asset of a release it publishes
  one for (GitHub's `digest`; GitLab's release checksum list), and `withChecksums` in `cli/helpers.go` sets it as the
  asset's `Digest` before the download is checked. A mismatch fails the install, an asset with none stays installable,
  and `--skip-hash-check` (with `skip_hash_check`) skips the list's fetch too
- A pointer release (a registry `pointer`, as llama.cpp's `nightly-tag.txt`) is followed in `provider.ResolvePointer`,
  which `ReleaseFor` and `ReleaseAt` apply after any provider's own, so providers return a release as the host gives it.
  Only the entry's pointer is followed, and only once. `TagName` stays the outer tag, the version the user sees and the
  manifest stores, while `Release.DownloadTag()` is where the assets live, so every download and asset-name hint match
  keys off the latter
- Interactive prompts must run only in the orchestrator goroutine, never inside a `parallel.Task` worker — `ui` is a
  shared single sink with one stdin reader, so concurrent prompts would interleave menus and race on stdin. The pattern
  is: parallel workers do network fetch + scoring (`SelectAssetAuto`) and return candidates; the orchestrator then
  prompts sequentially over the results (see `download`, `add`, `sync`). Non-prompt output (e.g. download progress) may
  be emitted from workers: `ui`'s separator state and writes are guarded by a mutex, so concurrent lines stay atomic and
  the deferred blank can't be double-flushed
- Manifest is read/written by the orchestrator goroutine only (not by parallel workers)
- Mutating commands acquire a file lock to prevent concurrent runs
- Package names must be simple identifiers (no slashes)
- Bin filenames stored in manifest include the extension (`bun.exe` on Windows, `bun` on Unix)
- Font installs on Windows require both a file copy and a registry entry; `font_windows.go` / `font_other.go` split
  handles this
