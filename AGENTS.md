# AGENTS.md

gitbin installs portable apps from GitHub and GitLab releases. Read [docs/DESIGN.md](docs/DESIGN.md) for the design
behind the code; the section to read before a change is named below. `README.md` is for users.

## After every code change

```sh
go build -o gitbin ./cmd/gitbin
go test ./...
gofmt -w .
dprint fmt
golangci-lint run ./...
```

## Tests

Tests that access gitbin state must call the package's `withHome(t)` helper. It sets `GITBIN_TEST_HOME` and the platform
home variables to a fresh temporary directory. The store package refuses to resolve the real user home from a Go test
binary when `GITBIN_TEST_HOME` is absent. Never weaken or bypass this guard; filesystem and tidy tests can delete
installed tools, manifests, cached assets or user fonts if they reach a real profile.

On Windows the same guard covers the font registry (`fontRegistry`, `font_windows.go`): under a test home it is a
directory there, and a test with no test home can neither register nor unregister a font. A test that wants a font to
read as installed makes it with `makeFontFile`, which registers it too.

The tests run on Windows as well as Linux, in CI and wherever gitbin is developed, so a test must not assume Unix:

- A fake executable (wedge's mallet) is written with `faketool.Write`, never as a `#!/bin/sh` file by hand. A package
  that calls `faketool.Write` calls `faketool.Main()` first thing in its `TestMain` (see any `main_test.go`).
- A binary or shim is named as it is on disk: `exeName("fzf")`, not `"fzf"`. Shim names, discovered binary names and the
  bin filenames in the manifest carry `.exe` on Windows.
- A path a test expects is built with `filepath`, and a directory the host chooses (the user font dir) is asked for
  rather than spelled.
- On Windows the fake tools need Git for Windows' `bin` on PATH. The dev skill covers running the tests on another os.
- A test of a new host call asserts the fake host saw no `Authorization`, or exactly its own token.
- `internal/cli` tests start a fake GitLab beside the fake GitHub (`fakeAPI`), so no lookup leaves the machine.

## Cross-compile

```sh
export CGO_ENABLED=0

GOOS=darwin  GOARCH=arm64 go build -o gitbin-darwin-arm64      ./cmd/gitbin
GOOS=linux   GOARCH=arm64 go build -o gitbin-linux-arm64       ./cmd/gitbin
GOOS=linux   GOARCH=amd64 go build -o gitbin-linux-amd64       ./cmd/gitbin
GOOS=windows GOARCH=arm64 go build -o gitbin-windows-arm64.exe ./cmd/gitbin
GOOS=windows GOARCH=amd64 go build -o gitbin-windows-amd64.exe ./cmd/gitbin
```

CI and GoReleaser set `CGO_ENABLED=0` for every target, so Linux release binaries are fully static with no libc
dependency. Keep tests and release builds on the same cgo setting.

CI tests on `ubuntu-latest`, `macos-latest` and `windows-latest`, plus `ubuntu-26.04-arm` and `windows-11-arm`, which
have no floating latest label. Validate runs `gofmt` and `dprint check`; lint runs on every platform's runner.

## Publishing

Bump `VERSION` and push. The pipeline (`.github/workflows/pipeline.yaml`) skips the release if tag `v<VERSION>` exists.
A version without a hyphen publishes from `main`; a prerelease version (with a hyphen) publishes only from an `rc-*`
branch. After Validate and the tests on every platform, Release creates a GPG-signed tag and runs GoReleaser: linux and
windows on amd64 and arm64, darwin on arm64, each archive with `LICENSE`, plus `SHA256SUMS` and its detached signature.

## Where the code misleads

- `ui`, `manifest`, `layout`, `journal`, `tidy`, `shim`, `vers`, `fetch`, `vendored`, `wedge`, `sig`, `upgrade` and
  `lock` are not in this repo; they are the separate module [golie](https://github.com/meop/golie), shared with goup,
  and `internal/store`, `internal/shim` and `config.Manifest` are thin names over it. The manifest format and the
  `~/.gitbin` layout are both tools' state on disk. Change them in golie, release there (bump its `VERSION`), then take
  it here with `go get github.com/meop/golie@v<VERSION>`. Read DESIGN.md, "Purpose and scope".
- A host's provider is not always known: `github.com` and `gitlab.com` are built in, other hosts come from the registry,
  the manifest or a probe. Read "Hosts and providers" before touching `internal/provider/hosts.go` or `resolve`.
- `Spec` (tag template and pointer) is looked up live from the registry at every call and never stored in the manifest.
  Providers return a release as the host gives it; `provider.ReleaseFor` and `ReleaseAt` follow the pointer. Read
  "Releases" before changing a lookup.
- `TagName` is the outer tag and what the user sees; `Release.DownloadTag()` is where the assets are. Anything about
  assets keys off the latter.
- `SelectBins` and `SelectFonts` are fresh selection only and never carry a prior choice over; that is `sync`'s
  decision. Read "Bins and fonts" and "Sync" before changing either.
- `internal/config/semver.go` is only gitbin's names for golie's `vers`, but version order (`CompareVersions`,
  `Matches`) is gitbin's own.
- `scoreAsset` filters nothing by name, and `active` is flat on purpose. Read "Asset selection" before changing scoring.
  Update `docs/asset-variants.md` when `toolPrefs` or `toolSpellings` changes.
- A shim's undo is recorded before the mutation it reverses, and a replaced version is deleted only after the manifest
  entry is written. Read "The manifest entry is the commit point" before changing what a command mutates.

## Conventions

- Putting a package back fresh is `renew`, not a `--reinstall` flag. `--force` (`add`, `sync`, `renew`; `addForceFlag`)
  is the only way a shim replaces a file in `~/.gitbin/bin` that `shim.IsShim` does not say gitbin stamped.
- One thing, one op or flag: never an op and a flag that do the same, and never two flags for one thing. A flag means
  the same on every command that has it and is the same flag in goup when goup has it. Do not copy a flag from another
  tool because it is there: take what is cleanest, and change both tools together.
- Two name comparisons exist, whole for commands that act and word start for commands that read. A new filter uses one
  of them; do not add a third. Read "Names and sources".
- All GitHub traffic goes through `internal/ghapi`, all GitLab traffic through `internal/gitlab`: never the `gh` or
  `glab` binary, a vendored copy of either, or their login. No command prompts for a token; `auth login` is the one
  place. A token goes only to its own host.
- Prompts run only in the orchestrating goroutine, never in a `parallel.Task` worker, and the manifest is read and
  written only there. Mutating commands take a file lock.
- Package names are simple identifiers with no slashes.
- `upgrade` moves gitbin and nothing else, and `Ensure` never looks for a newer wedge; only `pull` moves it. Never add
  the vendored tools to `upgrade`. Read "Upgrade, and gitbin as its own package" and "Vendored toolchain and pull".
- A mutating command's `✓ N` line has a `✗ M failed` counterpart and a `ui.Failures` table, including at every early
  return. Read "Flow model" before adding a command or a return path.
- Font installs on Windows need a file copy and a registry entry; `font_windows.go` and `font_other.go` split that.
- Update `docs/DESIGN.md` in the commit that changes a design it states.

## Output

Everything prints through golie's `ui`, with no wrapper of gitbin's between; the user's line-spacing rule is met by it.
The gitbin side:

- Never hand-roll prompt spacing with `Break()` at a call site; route through `ui.Prompt` and `ui.Menu`. A per-item loop
  may call `ui.Break()` at its top; a loop that may prompt calls `ui.StepEnd()` there instead.
- `downloadAllAssets` ends without a `Break()`; whatever starts the next step brings its own blank.
- Every dry-run bail says `ui.PreviewMsg` (through `ui.Gate`, which tidy's tables use too; `tidy --all` names its
  directory instead).
- Names mode (`--long-names`, `--short-names`) prints names and nothing else: an empty result is empty output.
- Per-package info lines are plain `ui.Out` in the shape `<subject> <verb> [<name>]`. Only `✗` and `✓` carry a mark. An
  asset already cached prints nothing.
- Spacing tests are golie's `ui/ui_test.go`; add to them when changing spacing behavior. Read "Output" for the reasons.
