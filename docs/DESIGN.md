# Design

What the code cannot say about gitbin: the invariants it keeps, the flows and why they are shaped as they are, the
decisions and the alternatives dropped, and the limits. `AGENTS.md` points here by section; `README.md` is for users.

## Purpose and scope

gitbin installs portable apps from GitHub and GitLab releases, through each host's API. A package is a release's assets
unpacked under `~/.gitbin`, with a shim in `~/.gitbin/bin` for each executable and a copy in the user's font directory
for each font. It needs no setup beyond putting `~/.gitbin/bin` on `PATH`, and it works with no token.

It is not a build system or a system package manager. It installs what a project's release already ships, and the
choices it asks of the user (which asset, which executables, what to name them) are the whole of its configuration for
that package.

What gitbin shares with goup, the same author's tool for one package, lives in the separate module
[golie](https://github.com/meop/golie): `ui`, `vers`, `fetch`, `vendored`, `wedge`, `sig`, `shim`, `upgrade`, `lock`,
`home`, and the backend of a package manager itself: `manifest`, `layout`, `journal`, `tidy`, `doctor`. goup keeps the
same manifest and layout for its one package, so a change to the manifest's format, its keys, pin levels, shim names or
the directories under `~/.gitbin` is a change to both tools' state on disk. Such a change is made in golie, released
there (its `VERSION`), and taken here with `go get github.com/meop/golie@v<VERSION>`. What is only gitbin's stays here:
the providers, the registry, asset selection, fonts, the commands and everything they print.

## Invariants

### The manifest entry is the commit point

Nothing partial is ever recorded. `~/.gitbin` matches the manifest after any run, whether it succeeded or not, and the
next run retries an untouched package rather than believing itself done.

A package is journalled (`internal/cli/journal.go`, on golie's `journal`) as it mutates the filesystem: each extraction,
shim stamp, shim removal, font install and font uninstall is paired, at the moment it happens, with the undo that
reverses it. An extraction is the placing of the new version and the move of the version file; their undos remove it and
point back. A shim's undo re-stamps it at the target it named when the undo was recorded, read from the shim itself. If
the package succeeds, its entry is written. If anything fails, the journal is rolled back newest first and the entry is
left as it was.

Two ordering rules make this work and are not to be relaxed:

- An undo is recorded before the mutation it reverses. `shim.Create` and `installFont` clear the destination first, so a
  step that fails can already have destroyed what it was replacing.
- The version a version file left is deleted only after the commit, because every undo restores from it. A version a
  running binary keeps is left for tidy.

Rollback runs past its own failures and reports each as a warning. The step that resists undoing is usually the locked
file that failed the operation, and stopping there would strand the steps recorded before it.

The bug this replaced: `gitbin up` run from inside pwsh found a pwsh update, could not restamp `bin/pwsh.exe` because
the running shell held it, and still wrote the new version and asset list while dropping the shim it had failed to
re-point. The manifest then named a version that was not on disk and had forgotten a shim that was, so the package
vanished from `gitbin ls`, looked up to date to the next `gitbin up`, and read as an orphan to `gitbin tidy`.

`remove` and `tidy` destroy rather than replace, so they have nothing to roll back. They get the same guarantee from
ordering: `remove` deletes a package's shims, then its fonts, then its extract dir, and drops the manifest entry last. A
shim that will not delete (a binary the running shell holds open) is a package failure, not a warning, and leaves the
entry whole so the retry has everything it needs. Dropping the entry first would strand the shim as an orphan only tidy
could name. `tidy` keeps the entry of an artifact that will not delete for the same reason, which for fonts would
otherwise be permanent, since nothing rescans for untracked fonts and tidy does not look for fonts other tools
installed.

### Concurrency

Interactive prompts run only in the orchestrating goroutine, never inside a `parallel.Task` worker. `ui` is one sink
with one stdin reader, so concurrent prompts would interleave menus and race on stdin. Workers fetch and score
(`SelectAssetAuto`) and return candidates; the orchestrator then prompts over the results in order. Non-prompt output,
such as download progress, may come from workers: `ui` guards its separator state and writes with a mutex. The manifest
is read and written by the orchestrator only. Mutating commands take a file lock so two runs do not overlap.

### Tokens

A token is optional and no command prompts for one: `auth login` is the one place one is asked for. A token goes to the
host it is for and to no other. `internal/httpc` sends it as a Bearer to the API's own authority only, removes any
`Authorization` it was handed, and strips it from a redirect to another host. A redirect from https to http is refused.
Probes are anonymous apart from `auth login`'s own. A test of a new host call asserts that the fake host saw no
`Authorization`, or exactly its own token.

All GitHub traffic goes through `internal/ghapi` on go-gh's API client with gitbin's own token, and all GitLab traffic
through `internal/gitlab` on GitLab's Go client. gitbin never runs the `gh` or `glab` binary, vendors one, or reads
their login. A vendored `gh` was part of gitbin until 0.20.0, when gitbin took over the API calls with its own client
and token.

### Tests cannot reach a real profile

The store package refuses to resolve the real user home from a Go test binary when `GITBIN_TEST_HOME` is absent. Tidy
and filesystem tests delete installed tools, manifests, cached assets and fonts, and the first Windows run of the suite
found one that deleted from the real registry. On Windows a font is installed by a registry value as well as a file, and
the registry belongs to the real user whatever home gitbin was pointed at, so under a test home the registry is stood in
for by a directory there.

## State on disk

`~/.gitbin/manifest.json` has an entry per installed package: its pin, resolved version, the release's tag as the
project spells it, the ordered list of selected `assets`, and flat `bin` (shim name to path) and `font` (name to path)
maps. A package may carry bins, fonts or both. A versioned install uses an `@` suffix in its key (`fzf@14`).

`bin_declined` and `font_declined` record the discovered artifacts the user did not select. Selected plus declined is
the full set found at install time (`PackageEntry.DiscoveredBins`, `DiscoveredFonts`), which `sync` compares with a
fresh discovery to decide between carrying the choices over and asking again. Without the declines, sync could not tell
a user who wanted a subset from a release that gained binaries, and would ask on every run. An entry written before
declines were tracked has none, so its set is just the selected keys and the package is asked once more on the next
sync, which then stores the full set.

Several selected assets are overlaid into one extract directory in `assets` order, later winning on a path collision, so
bins and fonts are tracked over the combined tree and not per asset. This serves releases split across assets: llama.cpp
ships CUDA runtime DLLs in a separate `cudart-*` asset that must sit beside the binaries, and some releases have a
libraries-only asset that contributes no binary. `assets` is kept so sync can fetch and overlay the same set again.

Extracted content is `~/.gitbin/extract/<key>/<version>/` (the assets overlaid, each without the one directory an
archive wraps itself in), beside `extract/<key>/version`, a file naming that version relative to itself. Shims are
stamped through it (`extract/<key>/version/<bin>`), so a shim's target and bytes are the same from release to release,
and wedge's shim reads the file when it runs.

- An operation unpacks into `extract/<key>/.<version>.new`, places it beside any directory of that version already there
  (as `<version>+<n>`, never over it, because a reinstall's old copy may be running) and moves the version file
  (`golie/journal.Place`, `Point`). After the commit `golie/tidy.PruneInstall` clears the key's directory of everything
  else, leaving what a running program holds for tidy.
- The pointer is a file and not a symlink or a junction because Windows hides, from an elevated process (an
  administrator's ssh login), a link a user made, while a file reads the same everywhere.
- A version a running program was started from is kept on every platform. A server outlives the update that replaced it,
  and macOS's firewall drops connections to a program whose binary is gone.

Downloaded assets are cached under `~/.gitbin/download/`. HTTP answers are cached under `~/.gitbin/cache`. Registry
files are `~/.gitbin/registry/<source>/*.toml` (pulled) and any `.toml` the user places under `registry/`; `tidy` never
touches them.

## Names and sources

### One word rule, two comparisons

A typed term meets a name one of two ways, and which one depends only on what the command does. The rule is shared with
wut (`docs/COMMANDS.md` in wut), so a name behaves the same in both tools.

- A command that acts (`add`, `remove`, `sync`, `info`) takes a name whole: `config.CanonicalName` resolves it to the
  manifest's or registry's key when it is that key or one of the entry's `aliases` (`SameName`: case aside, nothing else
  normalised, so two spellings of a name are two aliases). Anything else is left unchanged for the caller to report or
  search. An alias is another way to say a name, never a name to install under: add, remove and sync canonicalise first,
  carrying a `@pin` across, so the manifest, the shims and every later command see only the key.
- A command that reads (`find`, `list`, `outdated`) takes the start of a word (`WordStartsWith`; a word is what sits
  between characters that are not letters or digits, never the middle or end of one). Reading is wider than acting on
  purpose: it is where a half-remembered name becomes the one to act with. `find` also reads an entry's `owner/repo` and
  `descr`.

A new filter uses one of the two. A third comparison is the thing this rule exists to prevent.

### Resolving a name to a source

Nothing is searched and nothing is guessed: what the registry says needs no lookup, and anything else asks the hosts for
that exact path. Fuzzy GitHub search was removed in 0.22.0. The resolver is `internal/resolve`, driven by `chooseSource`
in `internal/cli/source.go`; `add`, `info` and `download` act on its result and `find` only lists it.

- A bare name is the registry's, the manifest's or a built-in's (`gh`), whole or as an alias, and is never looked up
  remotely. An unknown one is skipped with guidance to give a slashed name. The registry gives one match per distinct
  source its files list for the name, in host order, so a name two files disagree on is the same numbered pick as any
  other.
- A slashed name whose first component is a known host is a full path: a registry `source` it equals exactly (the
  registry's key is then the name), or else that project on that host, taken as given. The release fetch says whether it
  exists.
- A first component with a dot that is not a known host is probed with the rest as the project. If a provider answers it
  is a host for this run; if not, the name is a project path, and when it matches nothing the skip message says the
  probe found no supported provider. A dot alone cannot decide, since repository and group names have dots
  (`vercel/next.js`). A first component with a port is refused (`ValidHost`).
- Any other slashed name is `org/project` (or a longer path of groups): first the registry entries whose path is exactly
  it, on any host, in host order; if none, that exact path on every known host (`Hosts.Order()`), in parallel, each
  lookup asking for a release the request (version pin included) matches. GitHub's projects are exactly `owner/repo`, so
  a longer path is absent there without a request.
- A host's lookup is `Found`, `Absent` (not there, or no release matches) or `Failed` (rate limit, network or server
  error, which is not an answer). A failed host is shown as failed beside the matches or in the skip message, and never
  folded into "not found".
- One match goes to the normal intro gate. Several are a numbered pick, rows in host order, and `-y` takes the first,
  unless a host ahead of it failed (`Outcome.FailedAhead`): then the row it would take is unknown and the name is
  skipped with a message. With nobody to ask and no `-y`, the name is skipped too. No match skips that name and the rest
  go on.
- The package name is the registry's key when it has one, else the project's last path component. Names are simple
  identifiers, with no slashes.
- `find` with a slashed name uses the same rules and lists the registry's matches, else one row per host looked up:
  `found <version>`, `absent`, `failed: <reason>` or `unsupported`. `find` with a bare term is the registry's word-start
  match, and a term that finds nothing is just that: there is no fallback search.

### Hosts and providers

`Hosts` (`internal/provider/hosts.go`) answers which provider a host speaks, in this order: built in (`github.com` is
GitHub, `gitlab.com` is GitLab), the registry's `[host]`, the manifest's `host`, then a probe. A probe is anonymous
unless the host has a token file of its own, which only it is sent. It asks GitLab's `GET /api/v4/projects/<path>`, then
GitHub Enterprise's `GET /api/v3/repos/<path>` (`api.<tenant>.ghe.com` for a GHE.com tenant). The first three are a
known host. `Order()` is fixed (`github.com`, `gitlab.com`, then the others by name) and decides only a pick's rows and
what `-y` takes.

A probe lasts for the run. It is copied into the manifest's `host` map (`Remember`) only for a host something was just
installed from, so a `find` against a stranger leaves no trace, and never for a built-in or registry host. `remove` and
`tidy` drop a `host` entry no source is on, and `tidy` also drops one the registry now states. `auth login` uses the
same probe by token (`ProbeUser`) for a host not yet known.

A host two registry files give different providers is unusable. `Known` and `Order` leave it out even if the manifest
states it, it is never probed, and any use fails with the `HostConflict`, which names the host, the providers and the
files. A bare name with another usable source keeps that one. The registry is strict for the same reason:
`parseRegistryFile` refuses any key it does not know, a missing `source`, a `tag` without one `{version}`, a `pointer`
that is not a file name, or a provider other than `github` or `gitlab`, because the registry and gitbin change together
and a quiet ignore would hide a mismatch.

## Releases

### Which release is meant

What a project's tags look like is the registry's `tag`, not code (`config.TagTemplate`, `Registry.SpecFor`). 0.25.0
moved this out of gitbin: the stream ranking, the prefix guessing, the release lists with their page halving (added in
0.24.1 for openai/codex, whose list timed out) and the hardcoded `nightly-tag.txt` are gone. A release is now found only
by a direct endpoint or a prefix-matched tag query, and no release list is read.

- With no `tag` the spec has two forms, `v{version}` then `{version}`, and every lookup tries them in that order, so a
  bare-tagged project needs no entry. An explicit `tag` is the one form.
- The latest is the host's own (GitHub `releases/latest`, GitLab `releases/permalink/latest`), taken when its tag is one
  of the spec's forms and names no prerelease (`provider.Latest`). Otherwise, for each form, the newest stable tag with
  that form's prefix that has a release is fetched: `git/matching-refs/tags/<prefix>` on GitHub,
  `repository/tags?search=^<prefix>` on GitLab, paged to `maxTagPages`. The bare form has no literal prefix, so all tags
  up to the page cap are read and filtered by `Parse`. This is what lets one repository tagging several products
  (`rust-v1.2.3`, `bun-v1.2.3`) work from its entry. A latest that is not one of the spec's and finds no tag that is
  fails with `provider.NoTagMatch`, which names both forms for the default and the entry that would fit.
- An exact pin is the template's `Format(version)` fetched by tag, the bare tag when the `v` one is a 404. A tag passed
  on whole (sync re-fetching the latest it found) is used as given.
- A major or minor pin is the form's prefix plus `<major>` or `<major>.<minor>` with no trailing dot (`LinePrefix`), so
  a tag that is only the line (`v14`) is found. The best tag that `Parse`s and `Matches` is fetched, which drops
  `v140.0.0` and `v14.10.0`; if that tag has no release, the next one. A pin accepts a bare version (`14`, `14.1`) or a
  full literal tag (`bun-v1.2.3.4`, `b1234`): `ParseConstraint` strips leading junk, not just `v`.
- A tag is a version only if what sits between the template's text is one (`Parse`). The `Spec` is looked up live at
  add, sync, outdated and info time and passed down with the source; nothing of it is kept in the manifest. Each entry
  records its release's tag (`tag`) and renew fetches that tag; an entry from before tags were recorded is found by its
  version and gets its tag then.
- Prereleases: a tag with a prerelease part (`-rc.1`, `config.IsPrerelease`) is skipped by every major or minor pin,
  whether or not the host flags it. Floating follows the host's latest, which is never a flagged prerelease. Only an
  exact pin (`3.18.0-rc.1`, or the tag itself) names one. GitLab has no prerelease flag, so the tag decides there, and
  its `upcoming_release` ones are skipped by the latest and by a pin, though an exact tag still names one.
- Version order is gitbin's own (`config.CompareVersions`, `config.Matches`), in semver precedence: a release above its
  prereleases, `rc.2` above `rc.1`, build metadata ignored, so `sync` moves from `3.18.0-rc.2` to `3.18.0`. golie keeps
  only pin parsing and junk stripping.

### Pointer releases

A registry `pointer` names an asset (llama.cpp's `nightly-tag.txt`) whose content is the tag that holds the binaries.
`provider.ResolvePointer` follows it, once and only the entry's pointer, in `ReleaseFor` and `ReleaseAt` after any
provider's own lookup, so providers return a release as the host gives it and the behaviour is the same on both hosts.
`TagName` stays the outer tag, the version the user sees and the manifest stores. `Release.DownloadTag()` is where the
assets live, and every download and asset-name match keys off that.

### GitHub and GitLab specifics

- GitHub update checks go to GraphQL for github.com when there is a token, and otherwise, and for every other host, to
  one REST lookup per item through a bounded pool. Without a token github.com is REST only and has no GraphQL. The
  GraphQL batch asks `latestRelease` for a floating item (and the REST tag query when that tag is not the spec's) and,
  for a pin, one `refs` query by the template's prefix and line, two for the default spec, the `v` form preferred.
- `cache_ttl` is the age under which a kept answer is used without asking. Beyond it, `httpc` asks again with
  `If-None-Match` and answers a `304` from the kept body. Downloads are never kept.
- A host's rate limit is a gate in `httpc`: once a 429, a rate-limit 403, or any answer with no requests remaining and a
  reset time is seen, further requests to that host fail at once with the reset time, and the gate clears at the reset.
  Work on that host stops and says so; work on other hosts goes on.
- A 401 is `ErrAuthFailed` with the token's source named and `gitbin auth login <host>` suggested. There is no prompt
  and no retry.
- A GitLab release's assets are its links: a name and a URL, no size or digest. Image links and repeated names are left
  out. A link's name is its URL's last part only when that ends in a known file extension. A download is a plain GET of
  the link through the same client, and a final response that is HTML or lands on `/users/sign_in` is an error, never
  the asset. `provider.MatchAssets` picks what a download names: an exact name first, a glob only when none is.
- GitLab nests groups, so the project id is the escaped path and a source's path has two or more components.

### Checksums

A checksum is the provider's to supply. `Provider.Checksums` gives the SHA256 of each asset of a release that has one:
GitHub's `digest`, or on GitLab every release asset `IsChecksumFile` names, read with the shared `sha256sum`-format
parser. `withChecksums` sets it as the asset's `Digest` before the download is checked. A mismatch fails the install. An
asset with no checksum stays installable. `--skip-hash-check` skips the list's fetch too.

## Assets, executables and fonts

### Asset selection

`internal/asset` scores a release's assets by name, OS, architecture and extension, auto-picks when unambiguous, and
otherwise prompts. For how toolchain variants (`msvc`, `gnu`, `musl`) are ordered and why, see
[asset-variants.md](asset-variants.md); update it when `toolPrefs` or `toolSpellings` changes.

Nothing is filtered out by name before scoring. `scoreAsset` scores every asset and lets the scores sort out which looks
real. A wrong guess costs one download and a clear "no binaries found" error, because `FindBins`' magic-byte check after
extraction is the actual verification that something is a binary.

`SelectAssetAuto` keeps two scoring dimensions apart on purpose.

- `active` is name, OS, arch and extension, one point each, flat so that no dimension outweighs another. It decides the
  tie an asset is in. Only assets tied for the best `active` score are contenders; a checksum sidecar or source tarball
  drops out entirely and does not clutter "show more". Weighting how well the OS or arch matched into `active` would let
  a same-repo sibling with a better-spelled alias (`amd64` over `x86_64`) outscore the real binary and exclude it from
  the list, which is worse than a tie.
- If every candidate scores 0, so the package name did not match and nothing suggests a platform, archive or binary,
  selection returns `ErrNoCompatibleAsset` rather than the whole list. A monorepo release can ship 150 assets, and a
  wall of undifferentiated names is gitbin's heuristics coming up empty and not a choice.
- Everything else is a tie-break and never a bucket decision. `other` counts the distinct leftover words that are not
  the package name, a version or a platform alias, so `codex-x86_64-...` sorts before `codex-app-server-...`. That is
  openai/codex's real release, which ships several tools under one repository, all containing the package name, so the
  tie in `active` is real and the siblings stay visible together, ordered instead of by arbitrary alphabet. A repeated
  word counts once. `aliasWeight` orders by canonical spelling (`darwin` over `macos` over `mac` over `osx`), so
  `tool-linux-amd64` is listed before an equally valid `tool-linux-x64` and both stay visible.
- The long list (`Hidden`) sorts by `active`, then `wrongCount` (every non-host OS and arch key's weighted score), then
  `other`, so a near-miss outranks something confidently for another platform.

Name, OS and arch tokens come from one mechanism, `looseTokenize`. It tries every delimiter (space, `-`, `_`, `.`)
together and at each position prefers the longest span that resolves to a known token (package name, version or build
number, platform or toolchain alias), shrinking only when nothing longer matches. This recovers a compound alias
whichever delimiter borders it: `bottom_x86_64-pc-windows-msvc.zip` and `claude-win32_x64.zip` both mix delimiters that
no single fixed split could isolate. Known-name comparisons tolerate leading and trailing digits (`tokenEquals`,
`trimDigits`), so `win32` is the `win` alias and `codex123` is `codex`, while digits inside a token (`x86_64`) are left
alone. The version check used inside this search (`isStrictVersionToken`) validates the whole candidate span. A
first-character check, as `isVersionToken` does on already bounded tokens, would let `1.0-darwin-amd64` pass as one
version and swallow the OS and arch after it.

### Bins and fonts

The chosen assets are overlaid into one extract directory, then `FindBins` discovers every executable once across the
combined tree by the host's format: ELF magic on Linux, Mach-O on macOS, a `.exe` suffix on Windows; shared libraries
are excluded. Discovery is pure and has no name filter, so nothing is dropped there. Ranking happens at selection:
`SelectBins` splits compatible from hidden as asset selection does. Binaries whose name contains the package-name stem
(the leading run of letters and digits: `llama.cpp` is `llama`, `ast-grep` is `ast`) form the short list, and the rest
sit behind "show more"; when none matches, all are shown. The bin multi-select defaults to empty meaning all of the
short list, unlike assets, because one usually wants every related binary and one asset.

`ExtractPackage` classifies a suffix into a codec (none, `gz`, `bz2`, `xz`, `zst`) and whether it is a tar in one pass:
a codec appears bare (`tool.gz`) or tar-wrapped (`tool.tar.gz`, `.tgz`); `.zip` and `.7z` are self-contained readers.
Anything that is not a container is copied through as one file under its own name minus the codec's suffix. A bare
binary and a format gitbin cannot decode are treated alike, since nothing downstream needs the difference until
`FindBins` checks the content.

`SelectBins` and `SelectFonts` are fresh selection only: none is none, one is automatic, several prompt. They hold no
carry-over logic. Whether a prior selection can be reused is the caller's decision (sync, by comparing the full
discovered set), so whenever they prompt the user is genuinely asked. `selectAndNameBins` and `selectAndNameFonts` wrap
select and name into the one fresh flow `add` and `sync`'s reprompt share, and return the declined keys for the
manifest. Proposed shim and font names are checked against every other installed package: a conflict is a mandatory
rename, any other name an optional one. An executable keeps its file name as its shim name unless renamed at the prompt.

### Templates in the manifest

What the manifest keeps of the choices (`assets`, `bin`, `bin_declined`, as strings, with no schema change) is
`asset.Templatize` of them: the release's version as it is in the name (after any `v`), and the host's OS and arch as
the matcher knows them, written `{version}`, `{os}`, `{arch}`, only where `MatchTemplate` gives the name back. The
version is the tag the assets hang off (`Release.DownloadTag`), so a pointer hop is no obstacle. Sync expands them for
the new release (`resolvePriorAsset`, `expandBinKeys`); `{os}` and `{arch}` are any spelling the matcher knows for the
host, in any case. A string with no placeholder is an older manifest's and is found by hint. Templates are never
printed: output shows the file a template names (`asset.Shown`).

## Flows

### Flow model

Mutating commands that take several packages (`add`, `sync`, `download`, `upgrade`) follow one shape: what you asked for
(resolve args, asking what is needed to build the work), then what is about to be done (a gate table and a confirm, the
bail point), then minimal detail after (per-package child lines and a `✓ N` line). There is no "what happened" summary
table, since the gate, the child lines and the count already show it. At most two tables per operation, the second only
when a second decision round is needed (`add`'s shim gate, skipped when a package has nothing to create). All prompting
follows the first gate, so a command never opens cold with a prompt. The one exception is the numbered pick
(`chooseSource`), which settles which of several hosts' projects a name means before anything can be tabulated. All
commands go through the shared `ui.Gate` (golie): preview table, dry-run bail, confirm.

The `✓ N` line has a `✗ M failed` counterpart whenever anything failed. A real report was one package's shim failing
mid-run for an unrelated reason (a locked binary from a running process) while everything else installed, and the run
ended with only the `✓` line: nothing said, several screens after the inline `✗ pkg: reason` line had scrolled by, that
anything was wrong. This is not the adjacent duplication the output avoids elsewhere (`upgrade`'s dropped "found asset"
line, in git history, named one subject twice in a row); a live line and a closing report serve different purposes and
both stay.

Every command threads one `failedItems []ui.Failure` through its run beside the inline `ui.Fail` calls, and closes with
`ui.Failures(noun, failedItems, args, pkgOf)` right after the `✓` line, a name and reason table that keeps each reason
on screen. A package with several sub-failures in one pass (`add`'s shim and font loop, `sync`'s carry-or-reprompt loop)
keeps the first reason and appends one item per package. `ui.Failures` is also called at every early return, so a run
that fails before any `✓` line still reports what failed. Rows keep the order the names were typed in (`pkgOf` says that
a pinned key `rg@15` is the package `rg` was typed as); a run over the whole manifest has no names typed and sorts by
name.

### Add

Per argument: resolve the source and fetch the release, then the intro gate table (name, version, pin, source) and a
confirm, so the user can bail before any asset prompt or download is spent. That table has no asset column because the
asset is chosen after it. After opt-in, select assets per package, always through the prompt even when `SelectAssetAuto`
finds an unambiguous top score (`add.go` puts the chosen one back in a one-item compatible list before prompting). A
first install is when a wrong auto-pick is most consequential and least likely to be noticed, so confidence narrows the
list and never skips confirming it. A skipped package drops out.

Then one flat parallel download of every chosen asset across every ready package, in a single `num_parallel`-wide pool
and not nested per package, and a per-package parallel overlay and extract. Per result: select and name the bins and
fonts found over the combined tree (a package can carry both even when they came from different assets), a shim gate
table (name, version, artifact, target) and confirm, then create shims, install fonts and write the manifest, per
package, only for packages where all of it succeeded. A failed one is rolled back to what was installed before it, which
on a first add is nothing.

### Sync

A batch version check, then a slim outdated gate (name, version, update, pin, source) and confirm, so the user can bail
before any release fetch or download is spent. The gate is built from the version check alone and so precedes all
prompting. After opt-in, per package: fetch the release and re-resolve the stored asset set, all or nothing.

- If every stored asset still maps to one distinct asset in the new release (a stored name is a template; a name with no
  placeholder, as an older manifest has, is found by `asset.ResolveByHint`, hint only, with no scoring guess), the prior
  selection carries over silently. Matching tolerates exactly one token differing by a version or build bump
  (`llama-b1234-...` to `llama-b1245-...`, or a bare `0.1.0` to `0.2.0`), with the same leading and trailing junk around
  the digits and any order across the rest, but only when the new digit run is the release's own version. A differing
  token that does not land on the release's version is a packaging inconsistency and is rejected like any mismatch.
- The moment the mapping breaks (an asset renamed, gone, now ambiguous, bumped to another version, or two collapsing
  onto one) the whole set is discarded and the package falls back to add's fresh multi-select. The set is all or
  nothing.
- After download and extraction, bins and fonts are carried or asked again by the full discovered set: the fresh keys
  against `DiscoveredBins` and `DiscoveredFonts` (selected plus declined), tolerating a casing-only rename on either
  side (`sameKeySetFold`). A release re-casing a file (`...regular.ttf` to `...Regular.ttf`) should not force a
  reprompt. Identical aside from case means the layout is unchanged, so the prior selection and names carry over
  silently and the shims are re-pointed at the new version; silence is correct only here. The stored paths follow the
  new casing, since paths are case-sensitive on disk.
- Any other difference (a real rename, an extension change, membership change) asks again from scratch through the
  shared select-and-name flow, rename prompt included. No prior shim or font name is reused silently once it asks.
- The manifest entry (selected and declined) is written for each package that fully succeeded; the others are rolled
  back and left as they were.

### Renew

Putting a package back fresh is an operation of its own and not a `--reinstall` flag on `add` and `sync`. Wanting every
package fresh without moving any is as common as moving them, and a flag hid that inside another operation. `renew` is
sync's flow aimed at the release each package already has (by its recorded tag), so the choices made at add carry over,
and a `fixed` pin, which holds back a sync, does not hold back a renew. `--force` (`add`, `sync`, `renew`) is the only
way a shim replaces a file in `~/.gitbin/bin` that `shim.IsShim` does not say gitbin stamped, which is the one
destructive thing any of them can do.

### Unattended runs

`asset.Unattended` is no terminal or `--non-interactive` (`!ui.Interactive()`). `--yes` is not part of it. `--yes`
answers yes/no confirmations only: with a terminal every asset, bin, font and rename picker is still shown and `add`
still confirms the asset.

Unattended, every `asset` prompt takes its automatic answer or fails naming the package and the candidates, so no
command waits on stdin it cannot get an answer from. The automatic answer exists only where there is no choice: an asset
that was picked or the only compatible one, a single executable or font, what `sync` carries over. Several fitting
assets, more than one executable (even ones named for the package), more than one font, or a name taken, are errors.

`--non-interactive` exists because `isatty` alone cannot tell a human running gitbin from a script shelling out to
gitbin inside its own terminal: the child inherits that tty on stdin either way. The flag forces `ui.Interactive()`
false; `SetInput` in tests forces it true.

### Remove and tidy

`remove` looks up the entry (`not installed` for a miss), shows the gate (name, version, pin, source, assets; a dry run
shows the same table), then deletes shims, fonts and the extract dir in that order and drops the entry last. The work is
local filesystem only, so it is a plain sequential loop, and it ends with one `✓ uninstalled N package(s)` line and not
one per package. The ordering and what a failure leaves are under Invariants.

`tidy` removes broken installs (entries whose extract or shims are missing), orphaned shims in `bin/`, orphaned
extracts, orphaned cached downloads and stale HTTP answers. It does not scan the user font directory or the Windows font
registry for untracked fonts: fonts installed by other tools are not gitbin's.

### Upgrade, and gitbin as its own package

`upgrade` takes no arguments and upgrades gitbin and nothing else. A current one prints a single line; an outdated one
goes through the same gate and confirm, then one install and a `✓ upgraded gitbin to <version>` line. It asks GitHub for
plain pages and release downloads only, never the API (`golie/upgrade`): the newest release is read from where
`releases/latest` redirects, and the archive is checked against that release's own `SHA256SUMS`, and that against its
detached signature by the release key built into golie, before the running binary is replaced. So `upgrade` takes no
`GH` option and no `--skip-hash-check`, and works with no token, which is when a broken gitbin most needs to replace
itself.

Only the gitbin in `~/.gitbin/bin`, where the install script puts it, is replaced, reached directly or through a
symlink. One that runs from anywhere else (a package manager's, `go install`'s, a build) was put there by something
else, which is what upgrades it, and is refused in one line before the release page is asked anything.

gitbin is never one of its own installed packages. `add gitbin`, `sync gitbin` and `remove gitbin` are refused, each of
its own verb (`✗ gitbin: cannot add itself`), and `upgrade` is the one command about gitbin. `info gitbin` and `download
gitbin` only read its releases and are not refused. A refusal is a failure and not an info line, so the run exits
non-zero. Named beside other packages it is a failed item and the rest go on; named alone, the `✗` line is the whole run
and no failed table follows, since the table exists to keep a reason on screen after other packages' output and there is
none.

A vendored `gh` and wedge's `mallet` were once components `upgrade` moved alongside gitbin, and that was the bug:
someone typing `gitbin upgrade` means upgrade gitbin, and being asked about tools they never chose to install, gitbin's
own internals, has no meaningful answer. Upgrade now has one subject and no fan-out, with no `parallel.Run` pool and no
`✓ N component(s)` aggregate. If a second self-managed component ever belongs to the user and not to gitbin, restore the
multi-item shape then, and not for the vendored tools.

### Vendored toolchain and pull

wedge's `mallet` and templates are vendored at their latest release, never pinned. A pin had to be bumped for every fix,
and its releases move often (the 0.10.0 scheme of pins by content digest, replaced in 0.17.0). Its release is described
in golie (`golie/wedge`) and kept by `golie/vendored`. There are two calls, and the line between them is the design:

- `Ensure` never looks for a newer release. Every command that needs wedge calls `syncWedge`, which uses whatever is in
  the vendor directory with no network and no hash, fetching the latest only where there is none (a new machine, a
  removed directory) and saying so in the same `asset fetching` line any download gets.
- `gitbin pull` is the one command that moves it (`refreshWedge`). The user runs it to mean "go and get what's new". A
  tool updated behind a command the user ran for something else is what this replaced. It prints one line for wedge,
  then one per registry source, each golie's `vendored.Said`, so every tool that vendors one reports a refresh the same
  way. A wedge pull does not restamp shims; that is `gitbin renew`, by the user's choice, and `pull` says so when wedge
  moved. A dry run skips the sync entirely, since vendoring to preview something else would be a real write.

Nothing is used before it is checked: the archive against the release's `SHA256SUMS`, and that against its detached
signature by the release key built into golie (`golie/sig`). A release that fails leaves what was there. The directory
ends up holding the release's files and a `.version` written last, so a directory caught halfway reads as holding
nothing and is fetched again. `doctor` names it through golie's `doctor` package with the version it holds.

Registry sources are pulled in the same command (`config.fetchAndCacheRegistry`). It reads the repository's root listing
and takes every `*.toml` in it, not those in subdirectories, downloads each only when its hash differs from the copy
here, checks that each parses, and only then writes them into `registry/<source>/` and deletes cached files no longer
upstream. One bad file fails the source and changes nothing.

## Output

Everything prints through golie's `ui`, with no wrapper of gitbin's between, and the root command hands it what `--yes`,
`--dry-run`, `--verbose` and the name flags set. The line-spacing rule is the user's and is the same word for word in
golie, gitbin, goup, shire, wut and wut-config. The steps of a gitbin run are the ones in the flow model: what was asked
for, the gate, the work (downloads, sync's bins and fonts found, shims, the `✓` line that closes it), and what failed.
Each item's block in a per-item listing (`find`, `info`) is one too.

`ui.Break()` requests a blank line that is emitted only before the next output, and it collapses and never leads or
trails, so a Break at the top of any per-item loop is safe even when an iteration prints nothing. Reasons for the
choices that follow:

- Prompts: spacing comes from `ui.Prompt` and `ui.Menu`, never from a `Break()` at a call site, so a menu shown again
  inside one prompt ("show more") gets its own blank for free. Download progress is part of the work it serves, so
  `downloadAllAssets` ends without a Break and whatever starts the next step brings its own.
- A per-package loop that may prompt calls `ui.StepEnd()` at its top, and once more before the downloads, so the step
  after an answer starts after a blank while packages that ask nothing stay one tight block. A confirm's answer does not
  count, since what it lets through is its own step.
- A dry run always leaves a closing message (`ui.PreviewMsg`), because a bare preview table followed by silence reads as
  a hang. `tidy --all`'s dry run is the exception, as it already names the directory it would remove.
- Names mode (`--long-names`, `--short-names`) is output for a script, so `ui.Out`, `ui.Warn` and `ui.Pass` are silent
  under it and an empty result is empty output. Never `no packages installed`, which a script would have to recognise by
  its wording (wut reads `gitbin list --long-names` this way). Errors still print.
- Per-package info lines are flat plain `ui.Out` with the name inlined and the subject bracketed, in the shape
  `<subject> <verb> [<name>]` (`bin found`, `font found`, `asset fetching`), so a scan down the left edge groups by
  subject. Only `ui.Fail` (`✗`) and `ui.Pass` (`✓`) carry a mark. A decorated child level was tried and dropped: its
  lines floated between `add`'s two gates with no parent to nest under. An asset already in the download cache prints
  nothing, since the absence of an `asset fetching` line is the signal and a line for every cache hit would bury the few
  worth watching. `bin found` and `font found` name what the package is used by (a shim name, a font name) and only
  `sync` prints them; `add` shows the same in its table.
- Prompt headers carry the package name (`<pkg>: choose asset`) so a prompt that interrupts a tight loop says whose it
  is. Auto-selected paths return before the `Prompt` call, so non-prompting packages stay tight.
- `ui` has golden tests for blank-line placement; they are in golie's `ui/ui_test.go`.

## Limits

- Hosts: GitHub (github.com and Enterprise) and GitLab only. A host with a port is refused. A host that speaks neither
  is not supported, and a probe that finds nothing is reported as that.
- No search. A project the registry does not know has to be named by its path.
- A GitLab release's assets are its links, with no size or digest; a checksum exists only if the release publishes a
  checksum file.
- An asset with no checksum installs unchecked.
- A tag template has exactly one `{version}`.
- Selection is by name heuristics. A release whose assets name neither platform nor package fails with
  `ErrNoCompatibleAsset` rather than guessing.
- Fonts are installed and removed per user. Fonts other tools put in the font directory are never touched or cleaned.
- Shims keep the wedge that stamped them until `renew` restamps them.
- Older layouts and registry shapes are not read (0.19.9): gitbin reads only what it writes now.

## Where it is headed

No plan beyond what the code does is decided and recorded. Work that grows the registry (which projects can be
installed, and the upstream release changes some need) is tracked outside this repository, in
[gitbin-config](https://github.com/meop/gitbin-config)'s `release-matrix.md` and `release-policy.md`.
