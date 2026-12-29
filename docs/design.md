# ai-box: design

ai-box runs a coding agent harness (Claude Code or pi) inside a Docker
container on the user's Mac. The agent has full permissions inside the
container and reaches the host only through mounted folders. ai-box is a Go
program and the successor to claude-box (see `claude-box.md`). This document
describes its architecture. `docs/plan.md` describes the order in which to
build it.

## Priorities

These priorities come from the original requirements (`ai-box.md`) and the
design discussion that followed. They're the basis for the rest of this
document. A proposed change that conflicts with one of them should either be
reshaped or should change this list on purpose.

1. **ai-box owns its sessions.** Each box is identified by its UUID and
   nothing else. A folder is a property of a box, never a key: one folder can
   have many boxes over time, several running at once, and a blank box has no
   folder from the user at all. The same goes for the box's repo, which groups
   the boxes of one project across its checkouts. The harness on the host
   doesn't need to see or find box sessions.
2. **The core doesn't depend on any harness.** Everything harness-specific
   lives in an adapter behind one well-specified interface (section 6).
   Supporting a new harness means writing a new adapter, and nothing in the
   core should need to change.
3. **Sessions stay in the harness's own format.** ai-box stores what the
   harness writes, unchanged. When the format changes, ai-box may break in
   small ways, but no information is lost. When ai-box needs to understand
   something inside a session, such as its title or its messages, it asks the
   adapter through a harness-agnostic function.
4. **One data folder with a documented layout.** A person or another program
   can look in the data folder and find all boxes over time, when each was
   last active, its primary folder, its repo and its harness. Each running box also has
   a harness-agnostic status file that says whether the harness is busy, so a
   program can list running boxes and their status without knowing any
   harness (section 3.4). Searching session content goes through
   `ai-box search`, which works in a terminal or headless.
5. **The host is exposed only on purpose.** Environment variables are
   forwarded only when they're listed. Host folders are mounted only when the
   user or a profile asks for them. Blank and stealth boxes tighten this
   further, and a profile can't weaken them. Credentials are supplied through
   small interfaces (sections 4.2 and 4.4) so that stronger mechanisms can replace them
   later.
6. **Launches are fast.** Image layers are ordered for a low average launch
   time: a rarely changing base, a thin harness layer and optional profile
   layers. A launch never waits on the network when an image already exists.
   Harness updates happen in the background, at most once per update
   interval.
7. **The common operations are the easy ones.** These are, in order:
   starting a new box with the default profile, starting a new box with
   another profile, and resuming a recent box with its mounts unchanged.
   Changing the mounts of an existing box usually happens from inside the
   box, through the F1 menu.
8. **The CLI follows POSIX conventions.** Subcommands and flags have one
   meaning each, and an unknown word is an error.
9. **Few concepts.** A box has an ID and properties, one of which is its
   title. There are no labels and no special handling of git worktrees. A
   feature that can't be built in a streamlined way is left out, as
   persistent containers were. New modes, such as blank and stealth, are
   inputs to the existing mount plan and storage policy, not new code paths.
10. **Everything is testable without Docker.** Docker, the terminal and the
    clock are behind interfaces with fakes. Real-Docker tests confirm the
    fakes, and they're not the main way to test behaviour (`docs/plan.md`).
11. **One-time migrations stay outside the core.** The claude-box importer
    is a separate program that uses the public box-creation package. The core
    has no special cases for imported boxes.

## 1. Terms

- A **box** is a UUID (version 4) plus a set of properties stored in
  `box.json`. A box holds exactly one harness conversation, and it keeps its
  ID across container restarts and resumes.
- The **container** is the Docker container that currently runs a box. A box
  has at most one container at a time.
- The **primary folder** is the host folder the box was started in. It's a
  property of the box. ai-box never uses a folder path to identify a box or
  to locate its data.
- The **repo** is a property of the box that groups boxes of one project
  across checkouts. It comes from the primary folder's git remote
  (section 3.5). Like the primary folder, it is an index and never a key.
- The **title** is a property of the box. It comes from the harness (for
  example Claude Code's generated title) unless the user sets one. Boxes have
  no labels.
- A **harness** is the agent program run in the box. An **adapter** is the Go
  package that knows everything harness-specific (section 6).
- A **profile** is a named set of launch settings in the config file
  (section 4).

## 2. Package layout

```
cmd/ai-box/            main for the ai-box CLI
cmd/ai-box-import/     one-off importer from claude-box (section 14)
internal/paths/        data, config, cache and run folders; AI_BOX_* overrides
internal/box/          Box type, box.json schema, Store (create, load, save,
                       list, lock, running state)
internal/repo/         repo detection and URL normalisation (section 3.5)
internal/config/       config.toml parsing, profile resolution
internal/secret/       SecretSource interface and built-in kinds
internal/github/       TokenProvider interface, gh-based provider,
                       credential helper file
internal/mount/        Mount type, mount plan builder, box path naming
internal/policy/       storage policy (persistent, ephemeral) and the
                       --blank/--stealth switches
internal/prompt/       prompt composition
internal/harness/      Adapter interface, registry, shared types
internal/harness/claude/
internal/harness/pi/
internal/harness/fake/ test-only adapter driving a scripted fake harness
internal/docker/       Runner interface, exec implementation, fake
internal/image/        embedded Dockerfiles, tags, builds, version checks
internal/launch/       builds a LaunchSpec and runs the box (restart loop)
internal/tmux/         tmux config generation and session start
internal/ui/menu/      F1 menu (bubbletea)
internal/ui/style/     colours and text helpers shared by the menu and the picker
internal/ui/picker/    box picker used by resume, search and transcribe
internal/ui/lineedit/  line editor with path completion
internal/search/       search across boxes
internal/transcribe/   Markdown transcripts
internal/report/       exit reporting
internal/importer/     claude-box import logic, used by cmd/ai-box-import
internal/cli/          cobra commands, flag parsing, output formatting
assets/                Dockerfiles, base prompt, harness prompts, tmux.conf
                       template, pi extension; embedded with go:embed
testdata/              scrubbed fixtures
test/integration/      real-Docker tests (build tag `docker`)
```

Dependencies: `spf13/cobra` for the CLI, `BurntSushi/toml` for config,
`charmbracelet/bubbletea` and `bubbles` for interactive UI, `google/uuid`,
`rogpeppe/go-internal/testscript` for CLI tests. Nothing else without reason.

## 3. Data storage

### 3.1 Folders

| Folder | Default | Override | Contents |
|---|---|---|---|
| Data | `~/.local/share/ai-box` | `AI_BOX_DATA` | Boxes and image state. Durable. |
| Config | `~/.config/ai-box` | `AI_BOX_CONFIG` | `config.toml`, user Dockerfiles. |
| Cache | `~/.cache/ai-box` | `AI_BOX_CACHE` | Build contexts, update logs, run folders. |

The overrides exist mainly so that tests can run against temporary folders.

```
<data>/
  images.json               harness versions and last update checks
  boxes/<id>/
    box.json                properties (section 3.2)
    lock                    held with flock by the launcher while running
    update.lock             held briefly by writers of box.json (section 11)
    running.json            present while running (section 3.3)
    status/status.json      harness status for other programs (section 3.4)
    state/                  harness state, owned by the adapter
    work/                   the working folder of a blank box
<cache>/
  run/<id>/                 generated files mounted into the container:
                            composed prompt, secret files, GitHub token,
                            git credential config. Removed at exit.
  build/                    build contexts written from embedded assets
  update.log                output of background image updates
```

Generated files live under the cache folder, not `$TMPDIR`, because Docker
Desktop may not share `$TMPDIR` and then silently mounts an empty folder.
ai-box creates every host folder it mounts before starting the container, so
Docker never creates one as root.

Another program can list all boxes by reading `boxes/*/box.json`. A box is
running when its `lock` is held, and `running.json` gives the details.
`status/status.json` says whether its harness is busy.

### 3.2 `box.json`

```json
{
  "schema": 1,
  "id": "6f1c2b0e-3d4a-4c1e-9a77-0b5e8f2d9c11",
  "created_at": "2026-12-27T10:00:00Z",
  "last_active_at": "2026-12-27T11:42:13Z",
  "harness": "claude",
  "profile": "default",
  "title": "Fix tmux paste on Wayland",
  "title_source": "harness",
  "blank": false,
  "primary": { "host": "/Users/johan/code/x", "box": "/work/x", "mode": "rw" },
  "repo": { "id": "github.com/johanrosenkilde/x", "source": "remote" },
  "mounts": [
    { "host": "/Users/johan/code/lib", "box": "/work/lib", "mode": "ro" }
  ],
  "harness_args": [],
  "session_id": "2177d471-b1d7-457f-8cd9-bcb7654d1642",
  "imported_from": null
}
```

- `primary` is always set. For a blank box, `primary.host` is the box's own
  `work/` folder.
- `repo` is set for every box except a blank one, where it is absent
  (section 3.5). `source` is `remote`, `root` or `folder`.
- `mounts` holds the user's extra mounts (`-m` and F1 changes). Profile mounts
  are not stored here; they are resolved from the profile at every launch.
- `title_source` is `harness` or `user`. A user title is never overwritten by
  the harness title.
- `session_id` is informational. The adapter's session discovery is the
  source of truth.
- `last_active_at` is updated at start, at exit, and at every change of the
  harness status (section 3.4).
- Secrets are never written to `box.json`.

`internal/box` is the only package that reads or writes `box.json`. Writes go
to a temporary file followed by a rename. A reader that finds a higher
`schema` than it knows refuses to write the box.

### 3.3 Running state

The launcher holds an exclusive `flock` on `boxes/<id>/lock` for the whole
life of the box, including restarts. A second launch or resume of the same box
fails with a clear message. `running.json` contains `pid`, `container`,
`started_at` and `profile`. Readers trust the lock over `running.json`, so a
crashed launcher never makes a box look running.

At start, ai-box removes containers labelled `ai-box.box=<id>` whose box lock
isn't held. Those are left over from a crash.

### 3.4 Harness status

`boxes/<id>/status/status.json` tells other programs what the harness is
doing, in a form that doesn't depend on the harness:

```json
{
  "state": "busy",
  "since": "2026-12-27T11:42:13Z",
  "checked": "2026-12-27T11:42:58Z",
  "session": "2177d471-b1d7-457f-8cd9-bcb7654d1642"
}
```

- `state` is `busy` while the harness works on a turn, `idle` while it waits
  for the user, and `stopped` when the box isn't running.
- `since` is when `state` last changed.
- `checked` is when the launcher last confirmed the status. It works as a
  heartbeat.
- `session` is the harness session ID.

The file lives in its own folder because writers replace it with a
temporary file and a rename, and a rename onto a file that is bind-mounted
by itself fails. The folder is mounted read-write in the container at
`/run/ai-box/status/`.

Three writers keep the file up to date:

1. **Hooks in the container** switch `state` as events happen. The adapter
   contributes them to the launch (section 6.1). They call
   `ai-box-status busy|idle`, a small script that every harness layer copies
   in from the embedded assets. It writes the file with the schema above.
2. **The launcher** runs a poll every five seconds for as long as the box
   runs, with or without tmux. Each poll reads the adapter's `Status()`, which
   comes from the harness's own status file, and corrects a transition that
   the hooks missed. For example, interrupting Claude Code with Esc may not
   fire its `Stop` hook. Each poll also sets `checked` to the current time.
   When `state` changes, the launcher sets `last_active_at` in `box.json`.
3. **The launcher at exit** writes `stopped`.

Readers follow one rule: when `checked` is more than 30 seconds old, the box
isn't running, whatever `state` says. This covers a launcher that crashed or
a machine that went to sleep. `ai-box ls --json` combines the lock and the
status file: a box whose lock is free, or whose `checked` is stale, is
reported as `stopped`; otherwise ai-box reports `state`. Any ai-box command
that finds a status other than `stopped` for a box whose lock is free
rewrites the file to `stopped`, so stale files don't linger.

A running stealth box has a minimal entry so that other programs can see it
and its status: `boxes/<id>/box.json` holds only `schema`, `id`, `created_at`
(the start time), `harness` and `stealth: true`, and `status/status.json`
follows the same schema and heartbeat rules as for other boxes. The entry has
no primary folder, title, mounts or session. The launcher removes the whole
`boxes/<id>/` folder when the box exits, however it exits. The sweep removes
the folder of a stealth box whose lock is free, which covers a crashed
launcher. `ai-box ls` shows running stealth boxes and never lists stopped
ones.

### 3.5 Repo

The repo of a box groups the boxes of one project, whichever checkout folder
they were started in. It is stored in `box.json` as `{ "id": ..., "source": ...}`
and found on the host from the primary folder:

1. When the primary folder is inside a git work tree, the repo is the URL of
   the `origin` remote, or of the first remote listed when there is no
   `origin`. The URL is normalised to `host/path`: the scheme, the user and
   password, the port, a trailing slash and a trailing `.git` are removed, and
   the host is lower-cased. Nested groups are kept, so
   `git@gitlab.com:group/sub/name.git` becomes `gitlab.com/group/sub/name`.
   `https://github.com/owner/name`, `git@github.com:owner/name.git` and
   `ssh://git@github.com/owner/name/` all give `github.com/owner/name`. There
   is no code for a specific host. `source` is `remote`.
2. A git repo without remotes gets the name of its top-level folder, so a
   box started in a subfolder still counts as that repo. `source` is `root`.
3. A folder outside git gets its own name. `source` is `folder`. Two
   unrelated folders with the same name share a repo under this fallback,
   which is acceptable because the repo is a grouping.

A blank box has no repo, and extra `-m` mounts don't affect it.

The short form shown by `ls` and the picker is the last two path components
of a remote (`owner/name`) and the whole id otherwise. A filter matches the
full id or the short form.

The launcher detects the repo at launch, at resume, at each F1 restart and
when the box exits, because the repo and its remote are often created during
a session. `ai-box move` detects it again for the new primary folder. When the
primary folder no longer exists, the stored repo is kept.

## 4. Configuration

### 4.1 `config.toml`

```toml
default_profile = "default"
update_interval = "168h"           # harness update checks, default one week
# base_dockerfile = "~/.config/ai-box/base.Dockerfile"   # replaces the default base (section 8.1)

[env]                              # applies to every profile
TZ = { env = "TZ", optional = true }

[profiles.default]
harness = "claude"
forward_env = ["ANTHROPIC_BASE_URL"]

[profiles.default.env]
ANTHROPIC_API_KEY = { command = "security find-generic-password -s ai-box -w" }

[profiles.default.mounts]
"~/.npmrc" = { file = "~/.npmrc", optional = true }

[profiles.default.prompt]
text = "Prefer small commits."

[profiles.imaging]
extends = "default"
custom_dockerfile = "~/.config/ai-box/Dockerfile.imaging"

[profiles.docker]
extends = "default"
privileged = true
custom_dockerfile = "~/.config/ai-box/Dockerfile.docker-in-docker"
docker_run_args = ["--device", "/dev/fuse"]

[profiles.pi]
extends = "default"
harness = "pi"
```

Profile keys:

| Key | Effect |
|---|---|
| `extends` | One parent profile. Chains are allowed; a cycle or missing parent is an error. |
| `harness` | `claude` or `pi`. Required somewhere in the chain. |
| `env` | Environment entries (section 4.2). |
| `forward_env` | Host variables forwarded by name (section 4.3). Lists are concatenated along the chain. |
| `mounts` | Mount entries (section 4.2). |
| `prompt` | Prompt fragments (section 5). |
| `custom_dockerfile` | Extra image layer (section 8). `~` is expanded; relative paths are relative to the config folder. |
| `credential` | `auto` (default), `none`, or a credential kind of the harness (`api-key`, `subscription`). See `docs/credentials.md`. |
| `privileged` | `true` runs the container with `--privileged`. |
| `docker_run_args` | Extra `docker run` arguments. |
| `update_interval` | Overrides the top-level value. |

Top-level `env`, `forward_env`, `mounts` and `prompt` apply to every profile.
The top-level keys `default_profile`, `update_interval` and `base_dockerfile`
are global settings.
Layering order is built-in entries, then top-level entries, then the profile
chain from the root parent to the chosen profile. Later layers replace earlier
ones per variable or per mount target. Other keys are inherited and replaced
whole.

TOML has no null, so `false` removes an inherited entry: `GITHUB_TOKEN =
false` unsets the variable, and `"~/.npmrc" = false` drops the mount.

Unknown keys in the chosen profile, its parents or the top level are errors.
Unknown keys in other profiles make only those profiles invalid, and
`ai-box profiles` reports them. ai-box warns when other users can read the
config file.

The profile comes from `-p`, then `AI_BOX_PROFILE`, then `default_profile`.
When the config has no profile called `default`, ai-box uses a built-in
`default` profile with `harness = "claude"`, so a first launch works without
a config file.
A resumed box uses the profile recorded in `box.json` unless `-p` is given.
A profile change must keep the harness of the box.

### 4.2 Entries and secret sources

An env entry maps a variable to a literal string, `false`, or a source table.
A mount entry maps a box target to a source table or `false`. Targets that
start with `~/` or are relative are under `/home/user`.

| Source | Value |
|---|---|
| `{ env = "VAR" }` | The host variable. |
| `{ file = "path" }` | For env: the file's contents. For mounts: the file or folder itself. |
| `{ command = "..." }` | Stdout of a host shell command, with a two-minute timeout. |

Options: `optional = true` skips the entry when the source is unavailable,
with a warning for user-written entries. `mode = "ro" | "rw"` applies to
mounts, default `ro`. A `command` or `env` source used as a mount is written
to a private file under `<cache>/run/<id>/` and that file is mounted.
Error messages never include values.

`internal/secret` defines the interface:

```go
type Source interface {
    // Resolve returns the value, or ok=false when it is unavailable.
    Resolve(ctx context.Context) (value []byte, ok bool, err error)
    Describe() string // for messages, never contains the value
}

type Kind interface {
    Name() string                          // "env", "file", "command"
    Parse(table map[string]any) (Source, error)
}

func Register(k Kind)
```

A source table must contain exactly one registered kind key. New kinds, such
as a macOS Keychain lookup or a cached command, are added by registering a
`Kind`. The rest of ai-box never needs to change.

### 4.3 Environment

The container gets only named variables. Built-in forwarding covers `TERM`,
`COLORTERM`, `LANG`, `LC_*` and `TZ`. Profiles add names with `forward_env`
and values with `env`. On top of that, ai-box sets `GIT_AUTHOR_NAME`,
`GIT_AUTHOR_EMAIL`, `GIT_COMMITTER_NAME` and `GIT_COMMITTER_EMAIL` from the
host's git config, plus `AI_BOX_ID`, `AI_BOX_PROFILE` and `AI_BOX_HARNESS`.
The container user has the host's UID and GID, home `/home/user` and
passwordless sudo. The entrypoint creates it at container start
(section 8.1). `host.docker.internal` reaches the host.

Env values reach `docker run` through the Docker client's process
environment: the argv contains only `-e KEY`, so secrets never appear in the
argv or in `ps`. Values are still visible through `docker inspect`. Secrets
that a tool can read from a file are better delivered as mounts.

### 4.4 GitHub credentials

```go
type TokenRequest struct {
    BoxID   string
    Repos   []string // owner/name of origin remotes found in rw mounts
    Resume  bool
}

type Token struct {
    Value  string
    Expiry time.Time // zero when unknown
}

type TokenProvider interface {
    Token(ctx context.Context, req TokenRequest) (Token, bool, error)
}
```

The first provider runs `gh auth token` on the host, and is skipped when the
profile sets `GITHUB_TOKEN` itself. The launcher asks the provider for a token
at every start, resume and F1 restart. The token is written to
`<cache>/run/<id>/github/token`, mounted read-only, and exposed two ways:

- `GITHUB_TOKEN` in the environment, for the `gh` CLI.
- A git credential helper, configured for `https://github.com` only, that
  reads the file at each use. The configuration is a generated gitconfig that
  `GIT_CONFIG_GLOBAL` points to. The token file and the gitconfig are in one
  folder, mounted read-only at `/run/ai-box/github/`, so that a provider can
  replace the file while the box runs.

Because git reads the file rather than the environment, a later provider can
broker short-lived, repo-scoped tokens and refresh the file while the box
runs. Such a provider can use `Repos` to scope its tokens.

### 4.5 Model credentials and the proxy

The harness must reach its model provider, but the real API key must not enter
the container, where the model's shell could read and send it away. The
launcher therefore keeps the key and runs an HTTP reverse proxy for the box.
The container only gets a placeholder and the proxy's address.

**Where the key comes from.** Each adapter declares the credentials it needs
(section 6.1). For Claude Code that is `ANTHROPIC_API_KEY`. The launcher looks
for the value in this order: an entry of that name in the profile's `env`
(any secret source of section 4.2, or a literal), then the host environment of
the shell that runs `ai-box`. The default case needs no config file and no
plaintext on disk. The host environment is read for the declared names only,
so `forward_env` isn't needed for them. A host variable that the adapter names
as the upstream override (Claude Code: `ANTHROPIC_BASE_URL`) replaces the
default upstream URL, and in that case the proxy forwards there.

**The proxy.** While a box runs, the launcher serves the proxy on the host,
bound to `127.0.0.1` on a random port. Binding to loopback is no security
boundary, because containers reach the host's loopback through
`host.docker.internal`. The protection is a random token per box:

- The container gets the token in place of the key, in the variable that the
  adapter names, and the base URL `http://host.docker.internal:<port>` in the
  adapter's base-URL variable. Whatever the profile or the host environment
  sets for these two variables is replaced.
- The proxy rejects every request that doesn't present the token, in
  `x-api-key` or as `Authorization: Bearer`, with status 401. The comparison
  takes constant time.
- It removes both headers, adds the real key in the header that the adapter
  declares (`x-api-key`, or `Authorization: Bearer <key>`), and forwards the
  request over HTTPS to the adapter's upstream. Responses are streamed back
  without buffering, so server-sent events arrive as they are produced.
- The proxy lives as long as the launcher, across F1 restarts. The token is
  generated when a box first needs it and stored in the box's data folder as
  `proxy-token` (mode 0600; a stealth box keeps it in its cache folder, where
  it is removed with the box). The harness sees the same key on every resume
  and restart. Storing it is safe, because the token works only through the
  proxy of that box's running launcher. Imported boxes get one at their first
  launch. Neither the key nor the token is logged or put in an error message.

A model that can run commands in the box can still use the proxy while the
box runs and so spend the key's credit, but it can't read the key, and the
token is useless once the launcher exits.

**Subscription logins.** Besides API keys, an adapter can accept a
subscription token that `ai-box login` stored in the Keychain. The proxy
treats it like a key, with a different header. `docs/credentials.md` is the
design of the credential kinds, the store and the login commands.

**Launch message.** The launcher prints the credential in use, for example
`credential: ANTHROPIC_API_KEY from the host environment (sk-ant-…abcd), via proxy`.
When no key is found it prints a warning and says that the harness will ask
for a login. Blank and stealth boxes use the proxy in the same way.

**How the harness is pointed at the proxy.** An adapter's `Route` selects one
of two modes. Only the first is implemented.

1. *Base-URL mode.* The adapter names an environment variable for the base URL
   and one for the key. The launcher sets them to the proxy address and the
   token. This works for every harness that has a base-URL setting.
2. *Intercept mode (design only).* For a harness that can't override the base
   URL, the container resolves the provider's hostname to the proxy with
   `--add-host <hostname>:host-gateway`. The proxy listens on port 443 for the
   box and terminates TLS with a certificate for that hostname, signed by a
   per-box CA that the launcher creates. Only the CA certificate, never its
   key, is written to the run folder and mounted into the container: as an
   additional trust anchor in the system store (an entrypoint step that runs
   `update-ca-certificates`) and through `NODE_EXTRA_CA_CERTS` and
   `SSL_CERT_FILE`. The costs are real: the launcher intercepts TLS (the
   token still keeps outsiders away, but anything in the container that
   trusts the CA sees traffic to that hostname as valid), the trust store of
   the image is modified and different runtimes (Node, Python, Go, curl) read
   different variables, a harness that pins the provider's certificate fails,
   and a privileged port or a per-box address is needed for 443. The code has
   a TODO at the place where this mode plugs in, and the launcher refuses an
   adapter that asks for it.

Claude Code asks "Do you want to use this API key?" when `ANTHROPIC_API_KEY`
is set. `PrepareLaunch` approves the placeholder in the box's `.claude.json`
on every launch, resume and F1 restart (section 6.2).

## 5. Prompt composition

The harness prompt file is composed from four layers, in this order:

1. **ai-box base** (`assets/prompt/base.md`): the box's mounts with their
   host paths and access, and the rules of the box. These include that agent
   memory and changes to the harness config (settings, plugins) don't outlive
   the box, that notes worth keeping belong in the working folder, and that
   the agent should remind the user of this when they ask it to remember
   something or change its config.
2. **Harness part** (`assets/prompt/<harness>.md`).
3. **Host global file**: `~/.claude/CLAUDE.md` for Claude Code,
   `~/.pi/agent/AGENTS.md` for pi, when present.
4. **Profile parts**: `prompt.text` and `prompt.files` along the profile
   chain, root parent first.

A profile can drop layers with `prompt.omit = ["base", "harness", "host"]`.
The mount list in the base is always kept, because the agent can't work out
its own mounts otherwise.

The composed file is written to `<cache>/run/<id>/prompt.md` at every launch
and mounted read-only where the harness reads its global prompt. For Claude
Code, files that the host `CLAUDE.md` imports with `@` are resolved on the
host and mounted read-only at the paths Claude Code resolves them to in the
box.

## 6. Harness adapters

### 6.1 Interface

```go
package harness

type Adapter interface {
    Name() string

    // Image
    Layer() ImageLayer                                  // Dockerfile and build args
    LatestVersion(ctx context.Context) (string, error)  // e.g. npm view

    // State
    InitState(stateDir string, b *box.Box, host HostInfo) error // once, at box creation
    PrepareLaunch(lc LaunchContext) error                       // before every container start
    Mounts(ctx LaunchContext) ([]mount.Mount, error)    // state and shared config
    PromptPath() string                                 // in-box path of the prompt

    // Launch
    Command(ctx LaunchContext) []string                 // argv, incl. resume args
    Env(ctx LaunchContext) map[string]string
    CredentialKinds() []CredentialKind                  // ways to authenticate, in "auto" order (section 4.5)

    // StatusHooks adds what the harness needs to call ai-box-status on its
    // events: extra argv, env and generated files for the run folder.
    StatusHooks(ctx LaunchContext) (Contribution, error)

    // Sessions
    Session(stateDir string) (Session, bool, error)     // the box's conversation
    Title(s Session) (string, error)
    Messages(s Session) iter.Seq2[Message, error]
    Status(stateDir string) (Status, error)             // live status

    // Relocate moves the session so that the harness finds it after the
    // primary folder's box path changes from oldBox to newBox.
    Relocate(stateDir, oldBox, newBox string) error

    // PrepareForNewAccount rewrites the session's files so that they no
    // longer depend on the account or organization that created them. It
    // copies each file it changes to o.OriginalsDir first, never replacing an
    // existing copy. NewAccountRules is the version of the rules.
    NewAccountRules() int
    PrepareForNewAccount(s Session, o PrepareOptions) (Prepared, error)
}

type LaunchContext struct {
    Box       *box.Box
    StateDir  string
    RunDir    string
    Policy    policy.Policy
    SessionID string        // session to start or resume; fresh UUID for a new box
    Resume    bool          // a session exists and should be continued
    Host      HostInfo
    // CredentialKind is the kind that the proxy serves, and BoxToken the
    // placeholder that the box gets. Both are empty without a proxy.
    CredentialKind string
    BoxToken       string
}

type HostInfo struct {
    Home     string
    UID, GID int
    Platform string        // for example "darwin/arm64"
}

// CredentialKind is one way to authenticate to the model provider, such as an
// API key or a subscription login. The launcher keeps the value and serves a
// proxy (section 4.5). docs/credentials.md has the full field list.
type CredentialKind struct {
    ID, Label   string // "subscription", "Claude subscription"
    Env         string // host variable and profile entry; empty when only `ai-box login` provides it
    Stored      bool   // kept in the credential store
    Lifetime    time.Duration
    Upstream    string // "https://api.anthropic.com"
    UpstreamEnv string // host variable that replaces Upstream, may be empty
    Header      string // "x-api-key", or "Authorization" for "Bearer <key>"
    Route       Route
    Unset       []string // variables the box doesn't get
    Login       *Login
}

type Route struct {
    Mode       RouteMode // RouteBaseURL or RouteIntercept
    BaseURLEnv string    // base-URL mode: variable for the proxy address
    KeyEnv     string    // base-URL mode: variable for the placeholder
    Hostname   string    // intercept mode: the provider's hostname
}

type Contribution struct {
    Args  []string          // added to the harness argv
    Env   map[string]string
    Files map[string][]byte // written to the run folder, mounted read-only
}

type Session struct {
    ID    string
    Files []string // host paths of the transcript and its sidecar files
}

type Message struct {
    Role string    // "user", "assistant", "tool"
    Text string    // for tools: name and a short hint
    Time time.Time
}

type Status struct {
    State   string // "busy", "idle", "unknown"
    Updated time.Time
}
```

The core never parses a harness file. Everything it needs from a session goes
through `Session`, `Title`, `Messages` or `Status`. The status file in
section 3.4 is written by ai-box, not by the harness, so it has one format for
every harness. The harness writes its
files in its own format, and when that format changes, only these functions
need fixing.

Adapters register themselves in `internal/harness` by name. Adding a harness
means adding a package that implements `Adapter`, its Dockerfile layer and
prompt asset, and a contract test with fixtures (section 15.3).

`PrepareForNewAccount` exists for sessions that move between accounts, which
is what the importer does. It writes atomically, refuses symlinks and
non-regular files, and does nothing on a second run.

### 6.2 Claude Code

- **Image layer**: `npm install -g @anthropic-ai/claude-code@<version>`,
  auto-updater off, `CLAUDE_CODE_EVEN_MORE_DANGEROUSLY_SKIP_PERMISSIONS=1`.
- **State**: `state/` holds a private `.claude/` folder and a private
  `.claude.json`. `InitState` creates `.claude.json` from the host's file,
  with `/work` and the box path of every mount trusted, per-project MCP
  settings copied from
  the host project to the box path. The copy is kept with the box. Every mounted folder is trusted, because the
  mounts decide what the box can reach and that replaces Claude Code's own
  trust prompts. `PrepareLaunch` runs before every container start (launch,
  resume and F1 restart) and sets the trust again for `/work` and the box
  path of every current mount, so mounts added in the F1 menu are trusted.
  With an API key it also approves the box's proxy token
  (`LaunchContext.BoxToken`) in `customApiKeyResponses.approved`, so that Claude Code doesn't ask "Do you
  want to use this API key?". Claude Code records the last 20 characters of a
  key (`slice(-20)` in `cli.js` of release 2.0.30; newer releases are native
  binaries that have the same setting names). The token ends in a fixed
  marker, and approved entries with that marker that don't belong to the
  current token are removed. With a subscription it sets
  `hasCompletedOnboarding`, so that no login screen appears.
- **Credential kinds**, in the order of `auto`: the Claude subscription (the
  token of `ai-box login claude`, header `Authorization: Bearer`, the box gets
  `CLAUDE_CODE_OAUTH_TOKEN`, and `ANTHROPIC_API_KEY` and `ANTHROPIC_AUTH_TOKEN`
  are removed from its environment), then the API key (`ANTHROPIC_API_KEY`,
  header `x-api-key`). Upstream is `https://api.anthropic.com`, replaced by the
  host's `ANTHROPIC_BASE_URL` when set. Both use base-URL mode with
  `ANTHROPIC_BASE_URL`.
- **Mounts**: the private `.claude/` folder at `/home/user/.claude`
  read-write, `.claude.json` at `/home/user/.claude.json` read-write. Shared
  config from the host is mounted read-only on top of the private folder:
  `settings.json`, `skills/`, `agents/`, `commands/`, `output-styles/`,
  `keybindings.json` and `plugins/`. `plugins/` is also mounted at its host
  path, because plugin metadata records absolute host paths. Symlinks in the
  shared items are resolved on the host and their targets mounted. Anything
  else Claude Code writes, such as `projects/`, `history.jsonl`, `plans/`,
  `todos/`, `file-history/` and daemon files, goes into the private folder.
  This gives per-box prompt history and per-box memory.
- **Command**: `claude --dangerously-skip-permissions`. A new box adds
  `--session-id <SessionID>`, where `SessionID` is a fresh UUID from the
  launcher, so ai-box knows the harness session ID from the start. This UUID
  is separate from the box ID. A resume adds `--resume <SessionID>`. Then
  come `harness_args`.
- **Session**: the transcript under
  `.claude/projects/<encoded primary box path>/<id>.jsonl`, with its
  `<id>/` sidecar folder (subagents, tool results). When a transcript has a
  `continued-in` record, the session follows it to the newer transcript. When
  the recorded ID is missing, the newest transcript in the projects folder is
  used.
- **Title**: the last `custom-title`, else the last `ai-title`, else the
  first typed user prompt longer than a few words. Injected user records
  (`!` shell commands and their output, slash command tags, system reminders,
  records with `isMeta`) are neither titles nor messages. A box that has only
  `!` commands has no title yet.
- **Messages**: `user` and `assistant` records. Tool calls become one line
  with the tool name and a short hint (command, path, URL). Thinking, tool
  output, attachments and injected context are left out.
- **Status**: Claude Code's own `<pid>.json` in `.claude/sessions/`.
- **Status hooks**: the host `settings.json` is mounted read-only, so the hooks
  come from a generated settings file in the run folder, passed with
  `--settings`. `UserPromptSubmit` runs `ai-box-status busy`; `Stop` and
  `SessionStart` run `ai-box-status idle`. Claude Code runs these hooks in
  addition to the hooks of the user's `settings.json` (checked by an
  integration test).
- **Relocate**: moves the transcript and its sidecar folder from
  `projects/<encoded oldBox>/` to `projects/<encoded newBox>/`, and the
  memory folder with them. It refuses when the target already holds a
  transcript with the same ID.

### 6.3 pi

- **Image layer**: pi's npm package at a pinned version.
- **State**: a private `.pi/` folder, with shared config mounted read-only on
  top, as for Claude Code.
- **Command**: `pi`, with `--session <id>` on resume. `ANTHROPIC_MODEL`
  becomes `--model` unless `harness_args` contain `--model` or `--provider`.
  An embedded pi extension writes pi's own status file (`pid`, `sessionId`,
  `status`, `name`, `firstPrompt`, `statusUpdatedAt`) for `Status` and
  `Title`.
- **Status hooks**: the same extension also calls `ai-box-status` when its
  status changes between busy and idle.
- **Title**: pi's session name, else the first prompt.
- **Relocate**: moves the session file to the folder pi uses for the new
  box path.

The pi session format must be checked against a real pi run before this
adapter is written. The plan has a step for that.

## 7. Mount plan and storage policy

`internal/mount` turns the box, the profile and the adapter into a list of
`Mount{Host, Box, Mode}`. `internal/policy` decides how that list and the box's
state are treated.

**Box paths.** The primary folder is mounted at `/work/<folder name>`. Extra
mounts go next to it at `/work/<name>`, so a relative path like `../lib` means
the same inside and outside the box. When a name clashes, parent path
components are prepended with dashes until it is unique, so `~/a/x` and
`~/b/x` become `/work/x` and `/work/b-x`. Mounting the same host path twice
or a missing path is an error. A blank box's primary folder is at
`/work/blank`.

**Policy.** Two switches set the policy, and they are independent:

- `--blank` replaces the primary folder with the box's own `work/` folder. A
  profile mount with a `file` source reads from the host, so the launch fails
  with an error that mentions the profile and the mount target. This check
  comes before the check that the file exists.
- `--stealth` mounts the primary folder read-only, records nothing about the
  box once it has exited (while it runs, only the minimal entry of
  section 3.4 exists), and
  gives no GitHub token unless the profile sets `GITHUB_TOKEN`. Harness state,
  and the working folder of a blank stealth box, live in a Docker volume
  `ai-box-stealth-<id>` labelled `ai-box.box=<id>`, `ai-box.stealth=1` and
  `ai-box.launcher-pid=<pid>`. The volume survives F1 restarts, so a restart
  continues the same conversation: the launcher resumes it when the harness
  has done any work, which the status file shows.
  A profile mount with mode `rw` writes to the host, so the launch fails with
  an error, also before the existence check. `mount.Plan` rewrites the
  adapter's state mounts into subpaths of the stealth volume (Docker's
  `volume-subpath` mount option), and the launcher creates and fills the
  volume before the first run. The launcher removes the container and the volume when the box
  exits, however it exits, and the box can't be resumed. Telemetry and error
  reporting are turned off through the adapter's `Env`.

Two kinds of mounts are exempt from these checks:

- Mounts the user gives explicitly, with `-m` on the command line or with A in
  the F1 menu. They are always allowed, including `-m PATH:rw` in stealth.
- The adapter's read-only harness config mounts (settings, skills, agents and
  so on). They stay in blank boxes, and they are already read-only in stealth.

Mount sources of kind `command` or `env` produce private generated files, not
host folders, so the checks don't apply to them.

| | Not stealth | Stealth |
|---|---|---|
| **Not blank** | Normal box. Primary folder read-write. Resumable. | Primary folder and profile mounts read-only; a profile `rw` mount is an error. Nothing recorded. |
| **Blank** | Empty working folder under `boxes/<id>/work`, kept and resumable. A profile `file` mount is an error. | Empty working folder in the stealth volume. Only harness config and explicit mounts reach the host. Nothing recorded. |

Stealth needs a box ID for the container and volume names, but the box is
never stored beyond its minimal running entry. The full box, with its
mounts and title, and the initial harness state live in
`<cache>/stealth/<id>/` while the box runs, so the status bar and the F1
menu work. The launcher copies the state into the volume with a short
container that runs as root, and at an F1 restart it copies the files at the
top of the state (such as Claude Code's `.claude.json`) back out, lets the
adapter's `PrepareLaunch` change them and copies them in again. The
conversation stays in the volume. The F1 menu can write a transcript after a
warning has been accepted (section 11). The launcher takes the box
lock before it creates the entry, so the sweep doesn't remove a new entry. At startup, ai-box removes stealth containers and stealth
volumes whose launcher is gone, for example after a crash or reboot.
Containers and volumes also have the label `ai-box.data=<hash of the data
folder>`, and the sweeps only look at objects with their own data folder's
hash, so a second data folder (a test, say) never removes another's boxes.

A stealth box still leaves these traces on the host: Docker's disk while the
box runs, the stealth volume after a crash until the next ai-box start, the
shell history of the launch command, the terminal scrollback, whatever is
written through explicit `:rw` mounts, and whatever the agent sends out.

In code, the policy is a value passed to the mount builder, the adapter and
the launcher:

```go
type Policy struct {
    Blank   bool
    Stealth bool
}

func (p Policy) Persistent() bool { return !p.Stealth }
```

If stealth needs more than this value and a few checks, that's a sign the
design has gone wrong.

**Dependency folders.** The container runs Linux and the host runs macOS. For
`node_modules` and `.venv` at the root of the primary folder and of `rw`
mounts, ai-box mounts a per-platform folder from `boxes/<id>/state/deps/` over
them. It only does this when the folder exists or the root contains a matching
project file (`package.json`; `pyproject.toml`, `requirements.txt`,
`setup.py`, `setup.cfg`, `Pipfile`).

## 8. Images

There are three layers, and each one has a content-hash tag:

1. **Base** `ai-box-base:<hash>`: built from the base Dockerfile
   (section 8.1). The hash covers the Dockerfile, the build args and the
   upstream base digest.
2. **Harness** `ai-box-<harness>:<version>-<hash>`: `FROM` the base. It
   installs only that harness.
3. **Profile** `ai-box-profile-<name>:<hash>`: `FROM ${BASE_IMAGE}`, where the
   base image is the harness image. The hash covers the Dockerfile, the parent
   tag and the names, sizes and modification times of the files in the build
   context.

When an image with the wanted tag exists, no build runs, so an unchanged
launch costs one `docker image inspect` per layer. After a build, the two
previous tags of each repository are kept and older ones are removed.

### 8.1 The base image

The default base Dockerfile is embedded in ai-box
(`assets/docker/base.Dockerfile`). It starts from `node:lts-bookworm-slim`
and adds git, the GitHub CLI, bash, sudo, curl, jq, ripgrep, fd, shellcheck,
make and gcc; TypeScript, tsx, eslint and prettier through npm; and Python
with uv, ruff, mypy and pytest. It uses Debian because glibc avoids problems
with Python wheels and Playwright. Java, Go and cloud CLIs are not included;
profiles add them.

A top-level `base_dockerfile` key in `config.toml` replaces the embedded
default with the user's own file. Its folder is the build context. This makes
a move to Alpine, or any other distribution, a config change.

Every base image must satisfy this contract:

- It provides `node`, `npm`, `bash`, `sudo` and `git` on `PATH`.
- It has `/etc/passwd` and `/etc/group` as plain files.

Harness layers and the ai-box entrypoint rely only on the contract. They never
call `apt`, `apk` or another package manager. The entrypoint
(`assets/docker/entrypoint.sh`, copied in by the harness layer) runs as root,
creates the user with the host's UID and GID by appending lines to
`/etc/passwd` and `/etc/group` directly instead of calling `useradd` or
`adduser`, gives the user passwordless sudo through a file in
`/etc/sudoers.d`, and then runs the harness as that user. The image therefore
doesn't depend on the host's UID, and one image works for every user.

**Harness versions.** `images.json` records, per harness, the installed
version and when ai-box last checked for a new one. At launch:

- If no harness image exists, ai-box checks the latest version and builds in
  the foreground.
- Otherwise it launches on the recorded version. When the last check is older
  than `update_interval` (default one week), it starts a detached
  `ai-box internal update <harness>` process. That process checks the latest
  version, builds the new harness layer, and records it in `images.json` only
  if the build succeeds. The next launch uses it. Output goes to
  `<cache>/update.log`. It builds the profile layers of the harness's
  profiles with a `custom_dockerfile` too, and holds `<cache>/update.lock`, so
  only one update runs. After a failed update, `images.json` records the time
  as `attempted`, and the next launch starts another one after six hours.
- `--update` checks and builds in the foreground before launching.
- When offline, ai-box uses the recorded version and warns once.

## 9. CLI

```
ai-box [new] [-p PROFILE] [-m PATH[:rw]]... [--blank] [--stealth]
             [--title TITLE] [--plain] [--update] [-- HARNESS ARGS...]
ai-box resume [-p PROFILE] [--plain] [--last | --all] [BOX]
ai-box ls [-a] [--repo NAME] [--folder PATH] [--json]
ai-box show [--json] BOX
ai-box shell BOX [-- CMD...]
ai-box search [--repo NAME] [--folder PATH] [--harness H] [--since DUR] [--json] QUERY
ai-box transcribe [-o FILE] [BOX]
ai-box move [--keep-old] BOX PATH
ai-box profiles
ai-box rm [-y] BOX...
```

The hidden `ai-box internal` commands are run by ai-box itself: `status`,
`menu` and `harnesses`, which lists the adapters that the binary has
registered.

- Flags follow POSIX and GNU conventions through cobra. A word that isn't a
  known subcommand or a flag is a usage error. Everything after `--` goes to
  the harness unchanged.
- Bare `ai-box` means `ai-box new`.
- `BOX` is an ID prefix of at least four characters or an exact title. When
  it's ambiguous or missing and a terminal is attached, the picker opens.
- `resume` without `BOX` opens the picker on the boxes of the current
  folder's repo (section 3.5), across all checkout folders. Tab switches
  between this repo and all boxes. When the repo has no boxes, `resume` prints
  `No boxes to resume for <repo>.` to stderr and exits with an error, using
  the folder's name when the folder has no repo. `--all` opens the picker on
  all boxes directly. `--last` resumes the most recently active stopped box of
  the current repo without asking, and fails when there is none. A resume uses
  the box's recorded mounts, wherever it is run from. Resuming a box from
  another repo than the current one isn't the normal pathway: `resume` is
  built around the current repo, and Tab, `--all` and `resume BOX` exist for
  the rare exception.
- `--repo NAME` limits `ls`, `search` and the picker to the repo `NAME` (its
  full id or its short form), and `--folder PATH` to boxes whose primary
  folder is `PATH`. Both always take a value. `.` stands for the current
  folder's repo in `--repo .` and for the current folder in `--folder .`.
- `ls` prints the same output whether or not stdout is a terminal, and shows
  all boxes unless a filter is given. `search` with `--json` or without a
  terminal also searches all boxes unless a filter is given. The interactive
  picker (`resume`, and `search` in a terminal) is the only place with a
  default filter: it starts with the current repo's boxes, and `--repo` and
  `--folder` narrow it instead.
- `ls` lists boxes (and running stealth boxes), newest activity first: short ID, age or the harness
  status (`busy`, `idle`), harness, profile, repo (short form), primary folder
  and title. By default it shows the last 50 boxes; `-a` shows all. `--json`
  prints one JSON object per line, with the box properties (including `repo`)
  plus `running` and `state` as defined in section 3.4.
- `show` prints all properties of one box, with its repo, mounts and status.
  `--json` prints the same as `ls --json` does for that box.
- `rm` and `show` take the same `BOX` references as `resume`.
- `shell` runs `bash -l` or `CMD` in the running container of the box.
- `search` matches case-insensitively against the messages of every box,
  through the adapters. With a terminal, it opens the picker with matching
  boxes and a snippet for each, and Enter resumes the chosen box. With `--json`
  or without a terminal, it prints one JSON line per match with box ID,
  title, role, time and snippet.
- `transcribe` writes the box's conversation as Markdown, by default to
  `transcript-<title>-<short id>.md` in the current folder.
- `move` changes the primary folder of a stopped box to `PATH`, for example
  from one clone to another. When the folder name changes, the box path
  `/work/<name>` changes too, and ai-box calls the adapter's `Relocate` so the
  harness finds its session on the next resume. With `--keep-old`, the old
  folder stays as an extra `:rw` mount; without it, the old folder is no
  longer mounted. With a terminal and no `--keep-old`, ai-box asks which to
  do. A box that is running can't be moved. `move` refuses a blank box. It
  detects the repo again for the new folder.
- `profiles` prints one line per profile: its name, a marker for the default
  profile, its parent, and the env variable names, mount targets and other
  keys it sets, never values. An invalid profile is shown with its error.
- `rm` deletes stopped boxes, including their state and work folder. When
  stdin is a terminal it asks `[y/N]` first. Without a terminal it refuses
  unless `--yes` (`-y`) is given, which also skips the question in a terminal.

Messages go to stderr with the prefix `ai-box:`, `warn:` or `error:`.
ai-box's own errors exit with code 2. Otherwise ai-box exits with the
harness's exit code.

## 10. Launch sequence

1. Parse arguments. Load the config and resolve the profile. Errors stop here,
   before any build or secret command.
2. For a resume: load the box, take the lock, check the mounts (section 12).
   For a new box: create the box with the lock held. Stealth boxes skip the
   store.
   Detect the box's repo (section 3.5) in both cases.
3. Resolve secrets and the GitHub token. Write the run folder.
4. Make sure the images exist (section 8).
5. Build the `LaunchSpec`: image, mounts, env, command, labels, run args. The
   spec is a plain value, so tests can compare it with a golden file.
6. Run the container in tmux (section 11) or directly with `--plain`.
7. On exit: inspect the container, remove it, detect the repo again, update
   `box.json`, print the
   exit report, remove the run folder, release the lock.

The container is started without `--rm`, so ai-box can inspect it after exit.
Its labels are `ai-box.box`, `ai-box.harness` and `ai-box.stealth`.

## 11. tmux layer and F1 menu

When stdin and stdout are terminals, tmux 3.2 or later is installed and
`--plain` isn't given, the container runs in a private tmux server
(`tmux -L ai-box-<id>`) with a generated config. Without a usable tmux, ai-box
warns and runs plain. The config doesn't depend on the user's tmux config, and
it works inside an outer tmux. F1 is the only key binding, bound both as F1
and as the sequence `ESC [ P` that Ghostty sends for it. The config empties
the prefix table and keeps tmux's default mouse and copy-mode bindings. Mouse
scrolling, a large scrollback, OSC 52 copying, Shift+Enter and Ctrl+Enter work.

When the box ends, ai-box removes the server's socket. At startup it removes
the `ai-box-*` sockets in tmux's socket folder that no server listens on.

The pane runs a small script that sources the container's environment from a
private file in the run folder, runs `docker run`, records the exit code and
signals the launcher. The pane stays after the container exits
(`remain-on-exit`), so a restart replaces the container in the same pane and
the user's terminal doesn't flicker. When the harness exits with an error, the
script saves the pane's last screen, and the launcher prints it after tmux
closes.

The status bar shows the title (at most 40 characters, or the short box ID
when there is none), the primary folder's name, the profile, the
harness state and `F1 Menu`. It refreshes every five seconds by running
`ai-box internal status <id>`, which reads `box.json` and the status file and
prints the line. The launcher's poll (section 3.4) copies the harness title
into `box.json` when `title_source` is `harness`. The terminal window title is
the box title, cut the same way, from `ai-box internal status --title <id>`.
The F1 menu cuts the title at 40 characters too. `box.json` stores it whole.

F1 opens `ai-box internal menu <id>` in a tmux popup:

| Key | Action |
|---|---|
| ↑ ↓, j k | Select a mount. |
| A | Add a mount, with Tab path completion. Checked immediately. |
| D | Remove the selected mount. The primary folder can't be removed. |
| R | Toggle read-only and read-write. The primary folder is always read-write, except in stealth. |
| P | Choose another profile with the same harness. |
| N | Set or clear the title. Applies at once. |
| T | Write a transcript (section 9). In a stealth box, a warning box comes first and `y` accepts it. |
| Enter | Apply staged changes and restart. |
| ? | Show all keys when the popup is too small for the key help. |
| Esc, F1, Q | Discard staged changes. |

In a stealth box, T first shows a warning that the conversation will be
written to the host, which leaves a trace, with the destination path. Only `y`
accepts it, and Esc cancels. The menu process then copies the box's state out
of the stealth volume with a short helper container (labelled with the data
folder's scope, like the container of the volume copy) into a temporary folder
in the run folder (the launcher writes the image tag to `<run>/image` for
this), reads the conversation through the adapter, writes the
file itself and removes the copy. The file goes to the primary folder on the
host, the folder that the box was started in. A blank stealth box has no
primary folder on the host, so the file goes to the folder that the launcher
was started in.

The menu has a header with the box title, short ID, profile and repo. Below
it come the mounts as a table (host path, box path, access and a note) and the
key help as a table of group, key and action. A staged change has a symbol and
a word as well as a colour: `+ added`, `~ changed` and `− removed`. A line near
the bottom summarises the staged changes, and errors appear on their own
message line with a `!` prefix. A popup that is too small shows a short key
help, and `?` opens the full one. The colours are adaptive and readable on
light and dark backgrounds, and `NO_COLOR` turns them off. The background is
read from `COLORFGBG` and assumed dark otherwise, because a terminal query can
stall in a popup. The picker uses the same colours. It lists the age or the
harness state, short ID, title, repo, folder and harness as aligned columns,
cuts long values with an ellipsis, and drops the rightmost columns on narrow
terminals. Enter with nothing staged
closes the menu. Otherwise it checks the changes again, writes them to
`box.json` and a `restart` request file in the run folder, then stops the
container with `docker stop`. The launcher sees the request, reloads
`box.json`, resolves the profile again when it changed, detects the repo again
(`Launcher.RefreshRepo`), builds a new spec and starts a new container. The
new container resumes the same conversation, because the launcher finds the
box's session through the adapter, as on a resume. Packages installed in the
container and files in `/tmp` are lost, and the menu says so.

The launcher and the menu both change `box.json` while a box runs. Both use
`Store.Update`, which loads the box, applies a function and saves it under a
file lock, so that neither overwrites the other's change.

## 12. Missing mounts on resume

Before a resume, ai-box checks every host path in `box.json`. For each missing
path, it asks:

```
ai-box: /Users/johan/code/lib (mounted at /work/lib) no longer exists.
  1) continue without it
  2) use another folder
  3) abort
```

For the primary folder, option 1 isn't offered. Option 2 opens the line editor
with Tab path completion, and the new path is checked before it's accepted.
The answers are written to `box.json`. Without a terminal, a missing path is
an error.

## 13. Exit reporting

When a box ends, ai-box prints one line with the cause, based on
`docker inspect` (exit code, `OOMKilled`) and Docker events for the container:

| Cause | Line |
|---|---|
| Normal exit | `harness exited normally (code 0)` |
| Error exit | `harness exited with code N` |
| Out of memory | `container was OOM-killed (exit 137)` |
| Stopped or killed from outside | `container got SIGX from outside the box (exit N)` |
| Docker couldn't run it | `docker failed to run the container (code 125)` |

After that it prints how to continue (`ai-box resume <short id>`), except in
stealth. For a blank box that isn't stealth, it also prints the work folder's
host path, its number of files and their total size, so the user can find or
delete it. When a blank box starts, it prints the folder's path.

## 14. Importing from claude-box

`cmd/ai-box-import` is a separate program for a one-time migration. It uses
`internal/box` and the Claude adapter to create boxes, and the core of ai-box
has no knowledge of claude-box. The code is in `internal/importer`.

```
ai-box-import [--history FILE] [--projects DIR] [--map NAME=HOSTPATH]... [--dry-run]
ai-box-import --rewrite-existing [--dry-run]
```

`--history` defaults to `~/.local/share/claude-box/history.json` and
`--projects` to `~/.claude/projects`. Boxes are written to ai-box's normal
data folder, so the `AI_BOX_*` overrides apply. The sources are only read.

- History entries that share a session ID become one box. The newest entry
  gives the primary folder (`cwd`), the `-m PATH[:rw]` mounts (relative paths
  resolve against `cwd`) and the `-p` or `--profile` profile. The oldest entry
  sets `created_at` and the newest entry, or the last transcript record when
  it is later, sets `last_active_at`. Flags that ai-box doesn't have (`-w`,
  `-n`, `--label`, `--plain`, `--stealth` and so on) are dropped with a note.
  Entries of other programs (`pi-box`) and entries without a session are
  skipped with a note.
- The transcript is found by session ID in `DIR/*/<id>.jsonl`. The transcript,
  its sidecar folder and the `memory/` folder next to it are copied into the
  box's state folder under the encoded box path the Claude adapter uses
  (`/work/<name>`, named as in a normal launch). The title comes from the
  adapter. The repo is detected from the primary folder (section 3.5); when
  the folder is gone the repo is its name, and the box still imports, so that
  resume asks for a replacement folder.
- A transcript with no history entry in a `-work-<name>` folder needs
  `--map <name>=<absolute host path>`. Without a mapping it is listed as
  refused. The tool never creates a box without a host path. Folders named
  after host paths (such as `-Users-...`) hold host Claude sessions and are
  skipped.
- `imported_from` in box.json records `source` (`claude-box`), `session`,
  `old_id` (the newest history entry's ID) and `file` (the source
  transcript). A session that a box already records is skipped, so a second
  run imports nothing.
- `--dry-run` prints one line per session (action, session, host path, title,
  notes) and a summary, and writes nothing. A real run prints the same.

- The importer calls `PrepareForNewAccount` for every new box, with the
  originals going to `boxes/<id>/imported/original/`, at their path relative
  to the state folder. `imported_from.new_account_rewrite` in box.json records
  the rule version and the time. The Claude rules (version 1) apply to every
  record whose `message.content` is an array, including the
  `api-request-blob` records and the subagent transcripts:
  `thinking` and `redacted_thinking` blocks are removed, because their
  signatures belong to the organization; the server-side tool blocks
  (`server_tool_use` and the `*_tool_result` types of server tools) are
  removed, because they hold encrypted content; the `citations` field of text
  blocks is removed. A record left with empty content is dropped when only
  `parentUuid` fields of other records refer to it, and those records then
  point to its parent. Otherwise it keeps a text block `(omitted)`. All other
  lines stay byte for byte identical.
- `ai-box-import --rewrite-existing [--dry-run]` applies the rewrite to boxes
  that `imported_from` lists and that lack the current rule version. It
  refuses running boxes and prints one line per box and a summary.

claude-box had no blank boxes, so there is nothing of that kind to import.

## 15. Testing

The architecture keeps every decision in pure functions that take values and
return values: profile resolution, mount plans, launch specs, prompt
composition, session parsing. Side effects are behind small interfaces:

```go
package docker

type Runner interface {
    ImageExists(ctx context.Context, tag string) (bool, error)
    Build(ctx context.Context, b BuildSpec) error
    RemoveImage(ctx context.Context, tag string) error
    Run(ctx context.Context, s RunSpec, io IO) (exitCode int, err error)
    Inspect(ctx context.Context, container string) (ContainerState, error)
    Remove(ctx context.Context, container string) error
    Exec(ctx context.Context, container string, cmd []string, io IO) (int, error)
    List(ctx context.Context, labels map[string]string) ([]Container, error)
    CreateVolume(ctx context.Context, name string, labels map[string]string) error
    RemoveVolume(ctx context.Context, name string) error
    ListVolumes(ctx context.Context, labels map[string]string) ([]string, error)
}
```

The exec implementation calls the binary in `AI_BOX_DOCKER` (default
`docker`). Tests use a fake `Runner` in Go, or a fake `docker` binary for
end-to-end CLI tests. The test layers are described in `docs/plan.md`.

### 15.1 Keeping tests away from real boxes

Development and tests never touch the user's real boxes, data, containers,
volumes, images or tmux servers. This is enforced in code by the test guard
(`internal/testguard`), which is active inside every test binary and in any
process that has `AI_BOX_TEST=1`. It doesn't depend on the label scoping of
containers (`ai-box.data=<hash>`), which stays as an extra safeguard in
production.

**Docker.** Real-Docker tests run against a dedicated Docker-in-Docker daemon.
`scripts/test-docker.sh` starts or reuses the container `ai-box-test-dind`
(image `docker:dind`, privileged, `/var/lib/docker` on the volume
`ai-box-test-dind-data` so that image builds are cached between runs). The
daemon listens on `127.0.0.1:23750` and has the daemon label
`ai-box-test-daemon=1`.

The daemon requires mutual TLS. Binding to loopback is no boundary, because
Docker Desktop and OrbStack forward `host.docker.internal` to the host's
loopback, so any container on the user's Docker, including a real box, could
otherwise reach a privileged daemon. The script generates a CA, a server
certificate (SANs `127.0.0.1` and `localhost`) and a client certificate with
openssl into `dind-tls` under the test folder (mode 0700), regenerates them
when a file is missing or about to expire, and deletes the CA key right after
signing. The daemon container gets the server side through
`DOCKER_TLS_CERTDIR`. Tests use `DOCKER_TLS_VERIFY=1` and `DOCKER_CERT_PATH`
pointing at the client side. No box mounts the test folder, so no box can
present a client certificate. Certificates from anywhere else are never used.
`TestDaemonRefusesClientsWithoutCertificate` shows that a plain HTTP request
and a TLS handshake without a client certificate are refused.

The script stops the daemon container when it ends, also on failure or
interrupt. `AI_BOX_TEST_KEEP_DIND=1` keeps it running for faster iteration,
which is safe only because of the mutual TLS. The volume with the image cache
is always kept. The script exports `DOCKER_HOST` and
`AI_BOX_TEST_DOCKER_HOST` with the daemon's address, and sets `TMPDIR` to the
folder `/tmp/ai-box-test` (override: `AI_BOX_TEST_ROOT`), which is bind-mounted into the daemon container
at the same path, so that bind mounts of test folders resolve inside it. The
folder is short, because tmux socket paths are limited to about 100 bytes. The
daemon container and its volume are the only objects the script creates on the
user's own daemon. It never lists, and only starts, stops and removes those
two objects.

When the guard is active, `docker.Exec` refuses every call unless
`DOCKER_HOST` equals `AI_BOX_TEST_DOCKER_HOST`, no Docker context is set,
`DOCKER_TLS_VERIFY` is `1`, `DOCKER_CERT_PATH` is inside the temp folder, the
address is `tcp://127.0.0.1:<port>`, and the daemon reports the test label.
A fake docker binary, which the guard recognizes by a handshake flag, needs no
daemon and is always allowed. The binary end-to-end test sets `AI_BOX_TEST=1`
in the binary's environment, so the binary has the same guard. Tests that call
the docker binary directly go through `dockerCmd`, which applies the same
check.

**Folders.** While the guard is active, `paths.FromEnv` refuses a data,
config or cache folder outside the temp folder (`os.TempDir()`, with symlinks
resolved, so `/var` and `/private/var` on macOS compare equal). The defaults
under the real home folder fall outside it, so a test or an `AI_BOX_TEST=1`
run without the `AI_BOX_*` overrides gets an error. `testguard.UserHomeDir`
replaces `os.UserHomeDir` in the program and refuses a home folder outside the
temp folder in the same way.

**Host home.** The Claude adapter reads `~/.claude` and `~/.claude.json` only
through `HostInfo.Home`. `HostInfo.Check` refuses a home outside the temp
folder, and the launcher and the adapter call it before they read anything.
Tests pass a home folder that they created.

**tmux.** Every tmux call of a `tmux.Session` goes through one function, which
fails while the guard is active unless the server is a named one (`-L`) and
`TMUX_TMPDIR` in the session's environment is inside the temp folder. The
default tmux server and the default socket folder are refused.

**Guard tests.** `internal/testguard`, `internal/paths`, `internal/tmux`,
`internal/docker` and the Claude adapter have unit tests that show each
refusal above, and `cmd/ai-box` has a test that builds the program and shows
that `AI_BOX_TEST=1` turns the guard on in a process that isn't a test binary.
`scripts/check.sh` runs the unit tests with `HOME` set to a sandbox folder
that contains sentinel files at the default places of the data, config and
cache folders and of the host's `~/.claude`. It fails when a test changed or
created anything in the sandbox, which is what a test would do that reached
for a default folder.

## 16. Left out

These claude-box features are not part of ai-box: persistent containers
(`-n`), git worktree support (`-w` and host worktree handling), AWS presets,
labels, the separate `claude-box-ps` script (replaced by `ls`, `show` and
`shell`), macOS Keychain lookups of the host's own logins, the MCP OAuth login, cached
secrets, `copy` mounts and `adopt`. Copy mounts aren't needed because each box
has its own writable harness config with the host config mounted read-only on
top. The subscription login is described in `docs/credentials.md`.
