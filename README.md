# gitbin

A package manager that installs portable apps from GitHub and GitLab releases, through each host's API.

## Install

**Linux / macOS:**

```sh
curl --fail-with-body --location --no-progress-meter --url https://raw.githubusercontent.com/meop/gitbin/main/install.sh | sh
```

**Windows:**

```powershell
irm -ErrorAction Stop -Uri https://raw.githubusercontent.com/meop/gitbin/main/install.ps1 | iex
```

**From source:**

```sh
go install github.com/meop/gitbin/cmd/gitbin@latest
```

After installing, add `~/.gitbin/bin` to your PATH. Public releases install with no credentials at all.

A token is optional but lifts a host's rate limits: GitHub allows 60 REST requests an hour from one address without one
and 5,000 with one, and none of its GraphQL; gitlab.com allows about 500 API requests a minute without one and 2,000
with one. When a host turns requests away, gitbin stops work on that host and says when its limit resets.

```sh
gitbin auth login           # keep a github.com token; a fine-grained PAT with Contents: Read-only is enough
gitbin auth login gitlab.com
gitbin auth status          # each host with a token: its provider, where the token is from, and whose it is
```

A host's token is the first of its environment variables that is set, else the file `gitbin auth login <host>` keeps in
`~/.gitbin/token/<host>` (readable by you alone):

| Host                     | Environment                                           |
| ------------------------ | ----------------------------------------------------- |
| `github.com`             | `GH_TOKEN`, then `GITHUB_TOKEN`                       |
| the host `GH_HOST` names | `GH_ENTERPRISE_TOKEN`, then `GITHUB_ENTERPRISE_TOKEN` |
| `gitlab.com`             | `GITLAB_TOKEN`                                        |
| Any other host           | the file only                                         |

The Enterprise variables are for the one host `GH_HOST` names, as gh scopes them: a host a registry or a probe says
speaks GitHub's API is never sent them.

A token is sent to the host it is for and to no other, as a Bearer token, and is dropped from a download that redirects
elsewhere. gitbin never reads gh's or glab's own login.

## Usage

```sh
gitbin add fzf              # install latest fzf
gitbin add fzf@14           # install latest fzf 14.x (tracks within major)
gitbin add fzf@14.1         # install latest fzf 14.1.x (tracks within minor)
gitbin add fzf@14.1.0       # install exact fzf 14.1.0 (static, never updates)
gitbin add fzf ripgrep bat  # install multiple in parallel
gitbin add junegunn/fzf     # a project the registry does not know, looked up by its exact path on each known host
gitbin add github.com/junegunn/fzf  # ...or named in full, with its host
gitbin add gitlab.example.org/team/sub/tool # a host gitbin does not know is probed for its provider

gitbin list                 # show installed packages
gitbin list fzf rip         # show only packages a term starts a word of
gitbin find fzf             # list registry packages by name, alias, source or description
gitbin find regex           # ...when what you remember is what the tool does
gitbin find junegunn/fzf    # which known hosts have that project, with what release, and which failed to answer
gitbin info fzf             # show the latest release and its assets
gitbin info fzf@0           # the newest release a pin allows, as add would pick it
gitbin outdated             # check for updates
gitbin outdated fzf         # check updates for only packages a term starts a word of

gitbin sync                 # update all floating and major/minor-pinned packages
gitbin sync fzf             # update specific package

gitbin renew                # a fresh copy of every package, at the release each already has
gitbin renew fzf            # a fresh copy of specific package

gitbin download fzf         # download release asset to cache without installing
gitbin download fzf@0.60    # ...of the newest release a pin allows, as add would pick it
gitbin download --path /tmp fzf # download release asset to a specific directory

gitbin remove fzf           # remove package
gitbin tidy                 # remove unused cached assets, stale api answers and orphaned package dirs
gitbin tidy --all           # remove all cached assets

gitbin upgrade              # upgrade gitbin itself
gitbin pull                 # pull registry sources, and gitbin's own wedge, to their latest
gitbin auth login [host]    # keep a token for a host, default github.com (read from the terminal, or stdin with --with-token)
gitbin auth status [host]   # each host with a token, or just that host: its provider, where the token is from, whose it is
gitbin auth logout [host]   # remove the token kept for a host
gitbin doctor               # check system health
```

### Global flags

| Flag                | Description                                                                                 |
| ------------------- | ------------------------------------------------------------------------------------------- |
| `--dry-run`, `-n`   | Print what would be done without executing                                                  |
| `--yes`, `-y`       | Answer yes to confirmations; asset, executable, font and name pickers are still shown       |
| `--verbose`, `-v`   | Also print the checks and syncs of gitbin's vendored tools, and more detail on their errors |
| `--non-interactive` | Never wait on a prompt; where a choice is needed the package fails; for scripted use        |

### Per-command flags

| Flag                  | Commands                   | Description                                                                    |
| --------------------- | -------------------------- | ------------------------------------------------------------------------------ |
| `--force`, `-f`       | `add`, `sync`, `renew`     | Replace a file in `~/.gitbin/bin` that gitbin did not put there                |
| `--path`              | `download`                 | Destination directory (default: `~/.gitbin/download/`)                         |
| `--all`               | `tidy`                     | Remove all cached assets regardless of installation status                     |
| `--long-names`, `-l`  | `list`, `find`, `outdated` | Print names only, one per line, and nothing when there are none                |
| `--short-names`, `-s` | `list`, `find`, `outdated` | Print names only, space-separated on one line, and nothing when there are none |
| `--skip-hash-check`   | `add`, `sync`, `download`  | Skip SHA256 hash verification of downloaded assets                             |

### Version pinning

| Syntax       | Meaning        | Updates                                    |
| ------------ | -------------- | ------------------------------------------ |
| `fzf`        | Latest version | Yes — `gitbin sync` fetches newest release |
| `fzf@14`     | Latest 14.x    | Yes — within major only                    |
| `fzf@14.1`   | Latest 14.1.x  | Yes — within major.minor only              |
| `fzf@14.1.0` | Exact version  | Never — static pin                         |

A pinned package keeps the constraint as its name (e.g., `fzf@14`, not `fzf@14.2.1`); `gitbin list` shows the version
installed.

### Portable app support

gitbin finds the binaries in a release's archive on its own, and puts each on your PATH through `~/.gitbin/bin`. GitHub
releases are portable apps, so nothing else needs setting up.

You can select **multiple assets** from a single release, for builds split across assets — e.g. one whose shared
libraries ship in a separate archive that must sit beside the executables. Later selections win where files collide.

### Configuration

`~/.gitbin/config.toml` is **not created by default** — gitbin runs fine without it. Create it to override any of these
defaults:

```toml
cache_ttl = "5m"
no_color = false
num_parallel = 5
registry_sources = ["github.com/meop/gitbin-config"]
skip_hash_check = false

[color]
fail = "red"
info = "blue"
new = "cyan"
old = "magenta"
pass = "green"
warn = "yellow"
```

| Field              | Default                             | Description                                                                            |
| ------------------ | ----------------------------------- | -------------------------------------------------------------------------------------- |
| `cache_ttl`        | `"5m"`                              | How long cached version data stays fresh before re-fetching                            |
| `color`            | see above                           | Output colors by message type                                                          |
| `no_color`         | `false`                             | Disable colored output                                                                 |
| `num_parallel`     | `5`                                 | Max concurrent downloads                                                               |
| `registry_sources` | `["github.com/meop/gitbin-config"]` | Remote sources `gitbin pull` fetches registry files from                               |
| `skip_hash_check`  | `false`                             | Permanently skip SHA256 hash verification (same as always passing `--skip-hash-check`) |

### Registry

Package names like `fzf` are resolved to sources through the registry: every `.toml` file anywhere under
`~/.gitbin/registry/`, under any name, merged into one. Invalid TOML, or anything gitbin does not know, is a fatal
error. A file has at most two top-level tables, `pkg` and `host`:

```toml
[pkg.rg]
source = "github.com/BurntSushi/ripgrep"
descr = "Recursively search directories with regex, respecting gitignore."
aliases = ["ripgrep"]

[pkg.bun]
source = "github.com/oven-sh/bun"
tag = "bun-v{version}"

[pkg.llama.cpp]
source = "github.com/ggml-org/llama.cpp"
pointer = "nightly-tag.txt"

[host."gitlab.gnome.org"]
provider = "gitlab"
```

`source` is required: the package's host and path, as in `github.com/owner/repo`. `descr` is optional — one sentence
about the tool, shown as a column by `gitbin find` and under the header by `gitbin info`. `aliases` is optional too —
other names the tool is commonly called, accepted wherever the key is: `gitbin add ripgrep` installs `rg`. The package
is always installed, listed and shimmed under its key.

`tag` is optional: how the project names its release tags, with `{version}` standing for the version and everything else
literal (`{version}`, `rust-v{version}`, `bun-v{version}`, `jq-{version}`, `@biomejs/biome@{version}`). It must hold
`{version}` exactly once. Without it a package's tags are `v{version}` or, failing that, `{version}` alone, as are those
of a package the registry does not have, added by its full path; `v{version}` is preferred when both exist. A project
that tags another way needs an entry: gitbin asks for the project's latest release, and if its tag is not one of the
template's it says so and what entry would fit. With an entry, a pin looks only at tags of its template. A range pin
(`@14`, `@14.1`) takes the newest tag of that line, including a tag that is only the line (`v14`).

`pointer` is optional too: the name of an asset (`nightly-tag.txt`) whose content is the tag that holds the binaries. A
release with that asset is installed as the version its own tag says, with the assets of the tag the file names, a tag
of the same project; the file is followed once. Without it no asset is read as a pointer.

`[host."<host>"]` says which provider (`github` or `gitlab`) a host other than `github.com` and `gitlab.com` speaks, for
a host that should not be probed. Hosts are merged across files; if two files give one host different providers, that
host is unusable until the files agree, and using it reports the host, the providers and the files.

Two files may give one package name different sources. A bare name then matches each, and `add` asks for a pick in host
order (`-y` takes the first). The same source given twice is one entry.

`gitbin pull` fetches every `.toml` file at the root of each source in `registry_sources` and writes them into
`~/.gitbin/registry/<source>/`, each only when GitHub's copy differs from the one there, and deletes cached files no
longer upstream. You can also place your own `.toml` files under `~/.gitbin/registry/` in any layout — it is never
touched by `gitbin tidy` and is managed manually (or via `gitbin pull`, which only touches
`~/.gitbin/registry/<source>/`).

### How names are matched

A command that acts takes a name whole. `add`, `remove`, `sync` and `info` accept a package's key or one of its aliases,
exactly as spelled (case aside) — `rip` is not `ripgrep`, and a shorter spelling you want is another alias in your own
registry file.

A command that reads takes the start of a word. `find`, `list` and `outdated` match a term against the beginning of any
word, a word being whatever sits between characters that are not letters or digits: `go` finds `golangci-lint` and
`go-task`, and never `cargo`. `list` and `outdated` look at installed names and their aliases; `find` also looks at each
entry's `owner/repo` and `descr`. Look with `find`, then act with the name it shows.

### How a name finds its source

Nothing is searched, and nothing is guessed. gitbin looks a name up in the registry, or asks the hosts for exactly the
path you gave it:

- **A bare name** (`fzf`) is a registry name or alias, or something already installed, and nothing else. It is never
  looked up on a host; for a project the registry does not know, give `org/project`.
- **`host/path`** (`github.com/junegunn/fzf`, `gitlab.com/group/subgroup/project`) is that project on that host. A first
  part that is not a host gitbin knows but has a dot in it is probed (with that host's own kept token, if `gitbin auth
  login` kept one, else anonymously) to see if a GitHub Enterprise or GitLab server answers there; if one does it is a
  host, and if not the name is read as `org/project`. A host with a port is not supported.
- **`org/project`** (`junegunn/fzf`) is first matched against the registry's sources, and when none has that path, asked
  of every known host, with a release your request (a pin included) matches. The known hosts are `github.com`,
  `gitlab.com` and then any others gitbin has been told of or has installed from, by name. One match goes straight to
  the usual confirmation. Several are a numbered pick in that order, and `-y` takes the first, except when a host ahead
  of it did not answer (a rate limit, a network or server error): then gitbin cannot know which row it would have taken,
  and skips the name. A host that failed is reported as failed, never as not having the project. A name nothing has is
  skipped and the rest go on.

GitLab works as GitHub does, on `gitlab.com` and on self-managed hosts, with projects in nested groups. No release list
is ever read. A floating install, `sync` and `outdated` ask each host for its latest release alone (GitHub's
`releases/latest`, GitLab's `releases/permalink/latest`), which is the answer when its tag is one of the package's `tag`
template and no prerelease; when it is not, as in a repo that tags several products, the project's tags that start with
the template's text before `{version}` are asked for, and the newest stable one that has a release is taken. An exact
pin (`jq@1.8.1`) asks for the one release of the tag the template makes of the version, and a major or minor pin
(`jq@1`, `jq@1.8`) for the newest stable tag of its line, by the same query with the line added to the prefix (`v1.`). A
GitLab release has no prerelease flag, so a tag that names one (`v1.2.0-rc.1`) is one, and a release dated in the future
(an upcoming release) is never taken for the latest; both can still be asked for by their tag. A release's assets are
its links. Once something is installed from a host that was probed, its provider is kept in the manifest, so the next
run does not probe it again; a probe made by `find`, or for a host nothing is installed from, is forgotten. `gitbin
tidy` drops a kept host no installed package is on, and one the registry now states.

`gitbin pull` also moves the tool gitbin uses itself, kept under `~/.gitbin/vendor/`, to its latest release:
[wedge](https://github.com/meop/wedge), whose `mallet` stamps its shims. It says what it checked and what changed. No
other command looks for a newer one: each uses what is there, and only fetches one where there is none, as on a new
machine. A release is checked before it is used: its archive against the release's checksums, and those checksums
against their signature by the meop release key. Shims keep the wedge they were stamped with until `gitbin renew`
restamps them. `gitbin upgrade` checks gitbin's own release the same way.

## Behavior

- Each downloaded asset's SHA256 is checked before it is used, against the digest GitHub reports or, on GitLab, the
  release's checksum list (`checksums.txt`, `SHA256SUMS`: `sha256sum` format); a mismatch fails the install (bypass with
  `--skip-hash-check`). An asset the release gives no checksum for installs unchecked
- A package whose registry entry has a `pointer` (llama.cpp's `nightly-tag.txt`) installs from the tag the pointer asset
  names, in a release that holds only that asset; this works the same on either host
- `sync` keeps the choices you made at install time — which asset, which binaries to add, what to name them — as long as
  a release offers the same ones; if that set changes, it asks again from scratch. They are kept as templates, the
  version and your system and architecture in a name written `{version}`, `{os}` and `{arch}`
  (`jq-{version}-{os}-{arch}`), so the next release's file is found by name. Output always shows the real file names. An
  executable keeps its file's name unless you rename it at the prompt
- `--yes` answers only the yes/no confirmations: with a terminal, every asset, executable, font and rename picker is
  still shown
- With `--non-interactive` or no terminal, nothing is ever waited on. A choice is made only where there is none: the
  only asset that fits, or the assets, executables and fonts recorded for the package when it was added (`sync`).
  Anything else fails the package with the candidates named: several assets fit, more than one executable, more than one
  font, a name is taken
- A package that fails partway is rolled back to the version you had, so re-running the command simply retries it; other
  packages in the same run are unaffected
- `gitbin upgrade` replaces only the gitbin the install script put in `~/.gitbin/bin`. One installed another way (a
  package manager, `go install`) works the same and keeps the same `~/.gitbin`, but is upgraded by what installed it

## Where packages live

A package is unpacked to `~/.gitbin/extract/<name>/<version>`, and its shims in `~/.gitbin/bin` run it through
`~/.gitbin/extract/<name>/version`, a file naming that version. An update unpacks the new version beside the old,
rewrites that file, and only then removes the old version, so the shims stay the same files from one version to the
next, and a program still running from the old version (the shell you ran `gitbin sync` in, say) keeps running. A
version a running program was started from is kept, on every platform, and `gitbin tidy` removes it once nothing runs
from it: a server outlives the update that replaced it, and macOS's firewall drops connections to a program whose binary
is gone.

## Verifying releases

Release archives contain `LICENSE`. Verify the signed checksum manifest with the public release key before checking
downloaded artifacts:

```sh
gpg --verify SHA256SUMS.sig SHA256SUMS
sha256sum --ignore-missing --check SHA256SUMS
```

## License

[MIT](LICENSE)
