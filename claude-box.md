# claude-box: functional specification

This document describes what claude-box does for the person using it: its
commands, flags, configuration and effects. It describes implementation only
where claude-box interacts with outside systems such as Docker, git, GitHub,
AWS, tmux, the macOS Keychain and the agent's config folder.

## 1. Overview

claude-box runs a coding agent inside a Docker container on the user's Mac.
The agent has full permissions inside the container and reaches the host only
through mounted folders.

One launcher script serves two agents:

- Run as `claude-box`, it runs Claude Code with
  `--dangerously-skip-permissions`.
- Run under any name that contains `pi-box` (usually a symlink to the same
  script), it runs the pi coding agent, which has no permission prompts.

Both agents share one image, one profile store, one history and one set of
`CLAUDE_BOX_*` environment variables. Inline "(pi: ...)" notes give pi's
paths; section 13 lists pi's other differences. A separate script,
`claude-box-ps`, lists running boxes and opens shells in them (section 15).

**Terms.** A *box* is one launch with its own box ID. It keeps that ID when
the F1 menu restarts its container and when `resume` continues it. The
*container* is the Docker container that currently runs it.

**Host requirements:** Docker; tmux 3.2 or later for the status bar
(optional); git 2.48 or later for `-w`.

Messages from the launcher go to stderr, prefixed `claude-box:` (or
`pi-box:`), `warn:` or `error:`. Errors from the launcher exit with code 2.
Otherwise the launcher exits with the agent's exit code.

## 2. Launching a box

```
claude-box [-w] [-n NAME] [-i IMAGE] [-p NAME | --no-profile] [--label TEXT]
           [--plain] [--stealth] [--list-profiles] [-m PATH[:rw|:ro]]...
           [PROMPT...] [-- AGENT ARGS...]
claude-box resume | move | adopt | transcribe
```

When run in a folder, `claude-box` starts an interactive agent session in that
folder. The launcher reads its own flags up to the first word that isn't one of
them, or up to `--`. An unknown flag before that point is a usage error. Every
argument after that point goes to the agent unchanged. A free-text prompt
starts the interactive session with that prompt as the first message.
`claude-box -- --help` shows the agent's help.

A subcommand must be the only argument. For example, `claude-box -- resume`
or `claude-box -p X resume` passes "resume" to the agent as a prompt.

### Flags

| Flag | Effect |
|---|---|
| `-m PATH[:rw\|:ro]` | Mount an extra host folder or file. Read-only unless `:rw`. Repeatable. See section 3.1. |
| `-w`, `--worktree` | The agent works in a fresh git worktree that it creates inside the box. claude-box only. See section 11. |
| `-n NAME` | Use a persistent container `claude-box-NAME` that stays after the agent exits. See section 10. |
| `-i IMAGE` | Image tag to build and use. Default `claude-box:latest`. |
| `-p NAME`, `--profile NAME` | Use this profile. See section 5. |
| `--no-profile` | Ignore the store's profiles. Built-in and global entries still apply. |
| `--label TEXT` | A short label shown in the status bar, terminal title, `resume` and `claude-box-ps`. |
| `--plain` | Run without the status bar. |
| `--stealth` | Leave no session trace on the host. claude-box only. See section 12. |
| `--list-profiles` | Print the profiles and exit. |

### Environment variables

| Variable | Effect |
|---|---|
| `CLAUDE_BOX_IMAGE` | Default for `-i`. |
| `CLAUDE_BOX_NAME` | Default for `-n`. |
| `CLAUDE_BOX_PROFILE` | Default for `-p`. |
| `CLAUDE_BOX_PROFILES` | Path of the profile store. Default `~/.config/claude-box/profiles.json` (under `$XDG_CONFIG_HOME`). |
| `CLAUDE_BOX_LABEL` | Default for `--label`. |
| `CLAUDE_BOX_TMUX` | `0` turns the status bar off. When tmux is unusable, claude-box falls back to a plain run, and warns only if this is `1`. |

### Containers

A normal container is removed when the agent exits. It's named
`claude-box-<folder name>` (pi: `pi-box-`), with a suffix `-2`, `-3` and so on
when a container of that name already exists. Containers are labelled so that
`claude-box-ps` and exit reporting can find them and read their agent, their
folder and whether they're persistent.

### Launch

Errors in the store, in the chosen profile or in mount targets stop the
launch before the image is built and before any password-manager prompt. At
launch, claude-box prints the profile in use and the Anthropic credential
(section 3.5). On exit, it prints one line saying why the box ended
(section 14). The current folder must
have a name; `/` is refused.

### Mode compatibility

| | Normal | `-n` first run | `-n` later runs | `-w` | `--stealth` | pi-box |
|---|---|---|---|---|---|---|
| Status bar and F1 menu | yes | yes | no | yes | no | yes |
| F1 mount and profile changes | yes | view only | – | view only | – | yes |
| History, `resume`, `move` | yes | yes | session not tracked | no session | none | yes |
| Allowed with `--stealth` | yes | no | no | no | – | no |

Where the F1 menu is view only, the label (L), cached secrets (C) and
transcript (T) keys still work.

## 3. What the box contains

### 3.1 Folders

The current folder is the **primary folder**. It's mounted read-write at
`/work/<folder name>`, and the agent starts there.

Each `-m PATH` is mounted at `/work/<its name>`, next to the primary folder,
so a relative path such as `../foo` means the same inside and outside the box.
A mount is read-only unless the spec ends in `:rw`. When a name clashes with
the primary folder or another mount, parent path components are prepended
until it's unique: `~/.config/claude-box` becomes `/work/.config/claude-box`.
It's an error to mount the same host path twice, to give a missing path or to
give an empty spec.

When there are `-m` mounts, the agent gets a memory file at `/work/CLAUDE.md`
(pi: `/work/AGENTS.md`). It lists the primary folder and each extra mount
with its access and host path.

**Dependency folders.** When the image's OS or CPU differs from the host's,
`.venv` and `node_modules` at the root of the primary folder and of `:rw`
mounts get a per-platform folder inside the box. That folder persists between
runs and lives outside the working tree, so the Mac's own builds aren't
affected. This
applies only when the folder exists, or the root has `package.json`
(`node_modules`) or one of `pyproject.toml`, `requirements.txt`, `setup.py`,
`setup.cfg`, `Pipfile` (`.venv`).

### 3.2 The agent's config folder

The built-in entries (section 5.5) mount the active agent's config folder
(`~/.claude`, pi: `~/.pi`) **read-write**, so logins, settings and
conversations persist across boxes. They mount the other agent's config folder
read-only, so skills, agents and commands are shared. claude-box warns at
launch when the active agent's config folder is a copy, read-only or not
mounted.

Within the mounted config folder:

- **Symlinks** at any depth are resolved on the host and their targets
  mounted in their place, so skills linked from a dotfiles repo work. Dangling
  links cause a warning, except for known noisy ones such as `debug/latest`.
- **Host-path mirror:** the config folder, as the box sees it, also appears
  at its host path, because plugin metadata records absolute paths.
- **`@`-imports** (Claude Code only): files that the global
  `~/.claude/CLAUDE.md` imports, recursively, are mounted read-only where
  Claude Code in the box resolves each import, following Claude Code's own
  rules and depth limit. Missing files are skipped.
- **Transcripts:** only this folder's transcripts are visible (section 7.1).
- **Per-box state:** each box has its own Claude Code `~/.claude/sessions`
  folder (the box state folder, section 9) and its own in-memory
  `~/.claude/daemon` folder.

### 3.3 Claude Code's `~/.claude.json`

Each box gets a private, adjusted copy of the host's `~/.claude.json`.
Changes to the copy are discarded at exit, except in a persistent box. The
copy differs from the host file as follows:

- Every `/work/...` folder in the box is marked trusted.
- Per-project MCP settings (servers added with `claude mcp add` and
  `.mcp.json` approvals) are copied from the host repo's entry to the box
  path, so the user's MCP servers work in the box.
- When an API key is in use, it's pre-approved, so Claude Code doesn't ask
  "Do you want to use this API key?".

### 3.4 Environment

The host environment is forwarded into the box, except `HOME`, `PATH`,
`PWD`, `OLDPWD`, `SHELL`, `SHLVL`, `USER`, `LOGNAME`, `TERM`, `TMPDIR`,
`HOSTNAME`, `NVM_*`, `GIT_CONFIG_COUNT`/`KEY_n`/`VALUE_n`, `DISPLAY`,
`WAYLAND_DISPLAY` (pi's clipboard fails with them), `_`, and any multi-line
value. Profile entries override forwarded values, and a profile `null` unsets
a variable even when the host sets it.

The box also gets the host's git name and email as author and committer,
`host.docker.internal` for reaching the host, and a user with the host's UID
and GID, home `/home/user` and passwordless sudo.

### 3.5 Credentials

**Anthropic API key.** `ANTHROPIC_API_KEY` is chosen in this order:

1. A store or profile entry for it (a literal, a source, or `null`). An
   optional source that resolves to nothing falls through to the next steps.
2. A raw key (`sk-ant-...`) in the macOS Keychain item `Claude Code`.
3. `ANTHROPIC_API_KEY` in the host environment.

claude-box never gives Claude Code the `primaryApiKey` from `~/.claude.json`,
because that would move it off subscription billing.

**Subscription and MCP logins** (Claude Code only, macOS). The box gets a
private `~/.claude/.credentials.json` built from the Keychain item
`Claude Code-credentials`:

- When an API key is in use, the file has no subscription login.
- The file has MCP access tokens but no refresh tokens, because a server may
  rotate a refresh token on use and so log the host out. When a token expires,
  the user uses that server once on the host and starts a new box.

macOS prompts at most once per launch for Keychain access. Every launch
prints the Anthropic credential in use: the masked key and its source, the
subscription login, or none. On macOS, when there's neither a key nor a
login, claude-box warns that the user may need to `/login` inside the
container.

**GitHub.** Git in the box uses `GITHUB_TOKEN` (section 5.5) as its
credential for `https://github.com` only. GitHub remotes work without setup,
and the token isn't sent anywhere else. A mounted gitconfig can't override this.

### 3.6 Docker Desktop constraints

- Docker Desktop may not share `$TMPDIR` or `/tmp`, and then silently mounts
  an empty folder. Generated files that get mounted (credentials, the
  `~/.claude.json` copy, resolved secrets, copy snapshots, worktree pointer
  files) live in `~/.cache/claude-box` (pi: `~/.cache/pi-box`) and are removed
  at exit.
- Docker creates a missing mount source as root, which the box user can't
  write to. claude-box creates the host folders it mounts before the
  container starts.

## 4. The image

### 4.1 Contents

One image, based on `node:lts-alpine`, serves both agents. Besides Claude
Code and pi it has common shell tools (bash, curl, fd, GNU grep, jq, yq,
ripgrep, shellcheck, gcc, make), git and the GitHub CLI, aws-cli, kubectl,
helm and Terraform, Node with corepack enabled, TypeScript, eslint, prettier
and tsx, Python with uv, ruff, mypy, pytest and black, JDK 21 with a
pre-seeded Gradle, and Go (`GOTOOLCHAIN=local`) with gopls and golangci-lint.

The image turns off Claude Code's auto-updater and sets
`CLAUDE_CODE_EVEN_MORE_DANGEROUSLY_SKIP_PERMISSIONS=1`, so Claude Code asks
for nothing, not even for `rm`.

### 4.2 Building

Each launch rebuilds the image if the Dockerfile or a pinned upstream version
has changed: Claude Code, pi, the base image digest, Go, gopls and
golangci-lint. An unchanged build is instant. When offline, claude-box warns,
reuses the last known versions and launches as usual. After a build, the two
most recent previous builds of the tag are kept as a fallback, and older ones
are deleted.

A profile's `custom_dockerfile` adds a layer on top of the shared image
(`FROM ${BASE_IMAGE}`). The layer is built with the Dockerfile's folder as
build context, and its old builds are pruned in the same way.

## 5. Profiles and configuration

### 5.1 The store

Configuration lives in one JSON file, the profile store, at
`~/.config/claude-box/profiles.json` (or `$CLAUDE_BOX_PROFILES`). Both
agents share it. claude-box warns with a `chmod 600` hint when other users
can read it.

```json
{
  "version": 1,
  "default": "default",
  "env": { },
  "mounts": { },
  "aws": "...",
  "profiles": {
    "default": { "env": { "ANTHROPIC_API_KEY": "sk-ant-..." } },
    "eval": { "extends": "default", "env": { "ANTHROPIC_MODEL": "..." } }
  }
}
```

Top-level `env`, `mounts` and `aws` apply to every launch. A profile can have:

| Key | Effect |
|---|---|
| `env` | Environment entries (section 5.2). |
| `mounts` | Mount entries (section 5.2). |
| `extends` | Name of one parent profile. Chains are allowed. |
| `custom_dockerfile` | Dockerfile for an extra image layer (section 4.2). `~` is expanded; relative paths are relative to the store's folder. |
| `privileged` | `true` runs the container with `--privileged`. |
| `docker_run_args` | List of extra `docker run` arguments, such as `["--device", "/dev/fuse"]`. |
| `aws` | AWS preset (section 5.4). |

Unknown keys at the top level, in the chosen profile or in its parents are
errors. Unknown keys in other profiles don't block a launch, and
`--list-profiles` reports those profiles as invalid.

**Choosing a profile:** `--no-profile` selects no profile. Otherwise the
profile comes from `-p`, then `$CLAUDE_BOX_PROFILE`, then the store's
`default`. An unknown name is an
error that lists the available profiles.

**Layering:** entries apply in this order: built-in entries, then the store's
global entries, then the profile chain from the root parent to the chosen
profile. Later layers replace earlier ones target by target, and `null` turns
an inherited entry off. Other profile keys are inherited or replaced whole. A
cycle or a missing parent is an error.

### 5.2 Entries

An `env` entry maps a variable to one of:

- a string: the literal value;
- `null`: unset the variable, also if the host or a lower layer sets it;
- a source: `{"command": "<shell command>"}` (its stdout), `{"env":
  "<HOST VAR>"}`, or `{"file": "<path>"}` (its contents).

A `mounts` entry maps a target path in the box to a source or `null`. Targets
that start with `~/`, and relative targets, are under `/home/user`. Absolute
targets are used as-is. A trailing slash doesn't change the target. A `file`
source is a host file or folder; a `command` or `env` source is written to a
private file that is mounted.

Options on a source:

| Option | Effect |
|---|---|
| `"optional": true` | Skip the entry when the source is unavailable, instead of failing. A skipped mount that the user wrote produces a warning; skipped built-ins are silent. |
| `"cache": true` | For commands: remember stdout in the macOS login Keychain (section 5.3). |
| `"mode"` | For mounts: `ro` (default), `rw`, or `copy`. |

A **`copy`** mount is a writable snapshot taken at launch and discarded with
the box, so a box can't, for example, add hooks to `~/.claude/settings.json`
that Claude Code on the host would later run. Inside a copied folder, file
symlinks become copies of their targets, and folder symlinks stay links whose
targets are mounted read-only. Deeper mounts are left out of the copy, so
`~/.claude` can be a copy while `~/.claude/projects` is mounted back
read-write.

An entry that has only `{"mode": ...}` changes the mode of whatever a lower
layer mounts at that target, for example `"~/.claude": {"mode": "copy"}`.

A command runs in the host shell with a two-minute timeout. A non-zero exit,
a timeout, or blank output counts as unavailable. Error messages never
include values. Values in `env` are visible through `ps` and
`docker inspect`, so `mounts` are better suited to secrets.

### 5.3 Cached secrets

A command with `"cache": true` runs on the first launch, and its output is
stored in the macOS login Keychain (one item per command text). Later
launches read it without a prompt or network call. Editing the command
invalidates the cache, and a blank cached value counts as a miss. Off macOS,
the command runs on every launch. F1 → C re-runs all cached commands of the
profile, one at a time, so that a shared credential agent is unlocked only
once.

### 5.4 AWS preset

The `aws` key is either `"aws": "<aws profile>"` or
`{"profile": ..., "region": ..., "kube": ...}`. It can be set globally or per
profile, and the profile's value wins. The box gets short-lived credentials
for one AWS profile, and never the SSO cache or long-term keys:

- `AWS_PROFILE`, and `AWS_REGION` from `region` or the host's AWS config;
- a read-only `~/.aws/credentials` with only that profile's current
  credentials, from `aws configure export-credentials` on the host (SSO
  refresh may prompt). If this fails, the launch stops;
- unless `kube` is `false`, and when `kubectl` exists on the host: a read-only
  `~/.kube/config` with only the contexts whose user authenticates through
  that AWS profile.

Explicit `env` or `mounts` entries for the same targets win. At launch,
claude-box prints a one-line summary.

### 5.5 Built-in entries

These apply unless the store overrides or disables them:

| Target | Default |
|---|---|
| `env.GITHUB_TOKEN` | `gh auth token`, optional, only when the host has none. |
| `mounts.~/.npmrc` | Host `~/.npmrc`, read-only, optional. |
| `mounts.~/.claude` (pi: `~/.pi`) | Active agent's config folder, read-write. |
| `mounts.~/.pi` (pi: `~/.claude`) | Other agent's config folder, read-only, optional. It exposes that agent's credential files; `null` drops it. |
| `mounts.~/.claude/projects` (pi: `~/.pi/agent/sessions`) | Transcript isolation (section 7.1). `null` shows all transcripts. |
| `mounts./gitdir` | Git folder for a host worktree (section 11.2). |

### 5.6 Created and managed content

**First run.** If there's no store and an Anthropic API key is available
(Keychain or environment), claude-box creates the store with:

- `default`: sets `ANTHROPIC_API_KEY` to that key as a literal, and is the
  store default;
- `example`: a non-functional profile that shows every feature (a parent,
  a custom Dockerfile, literal, `null`, env and command values, mounts in each
  mode, and the config folders as copies);
- `docker`: gives the agent its own Docker daemon.

With only a subscription login, no store is created. `--no-profile` never
creates a store, and stealth never creates or changes one.

On every load of an existing store, claude-box rewrites `example` to its
canonical form, overwriting any edits, and adds `docker` if it's missing. It
creates the sample Dockerfiles in `~/.config/claude-box/`, and upgrades them
unless the user has edited them.

**The `docker` profile** extends `default`, is privileged, and adds Docker
with a daemon that starts inside the box on the first `docker` command,
ignoring an inherited `DOCKER_HOST`. Its storage is removed with the
container.
The host's Docker isn't shared.

### 5.7 Listing profiles

`--list-profiles` prints one line per profile: its name, whether it's the
default or active, its parent, and the variable names, mount targets and
other keys it sets, never values. Invalid profiles show their error.

## 6. Status bar and F1 menu

### 6.1 The tmux layer

An interactive box runs inside its own tmux session, with a status bar at the
bottom, when stdin and stdout are terminals, tmux 3.2 or later is installed,
and neither `--plain` nor `CLAUDE_BOX_TMUX=0` is given. The layer doesn't
depend on the user's tmux config and works inside an outer tmux. The agent is
the only pane.

There's no prefix key, so the agent keeps Ctrl+B; F1 is the only binding.
Mouse scrolling, 100,000 lines of scrollback, PageUp at the prompt, copying
through OSC 52, and Shift+Enter and Ctrl+Enter all work. Middle-click pastes
the host's selection without trailing newlines, so a pasted line isn't
submitted.

When the agent exits with an error, its last screen is printed to the
terminal after tmux closes, so startup errors stay visible.

### 6.2 Status bar

```
 [label] Fix tmux paste on Wayland · xbow-runtime · eval · F1 Menu
```

From the left: the label as a coloured pill, the session title, the primary
folder's name, the profile (or `no profile`) and `F1 Menu`. The title is the
latest `/rename` title, else Claude Code's generated title, else `claude-box`;
for pi, the `/name`, else the first prompt, else the start of the session ID.

The bar refreshes every 5 seconds. The terminal window title is `<label> -
<session title>`, or only the session title when there's no label. With a
label, the fallback titles (`claude-box`, pi's first prompt or session ID) are
left out.

Labels are cleaned: control characters become spaces, `#` is removed, and
they're limited to 48 characters.

### 6.3 F1 settings menu

F1 opens a popup with two sections. Keys work in either case.

**Mounts.** The primary folder, then each extra mount, as the launch would
resolve them: host path, box path and access.

| Key | Action |
|---|---|
| ↑ ↓, j k | Select a mount. |
| A | Add a mount. Relative paths, `~` and `:rw` work; Tab completes paths. The path is checked immediately. |
| D | Remove the selected mount. The primary folder can't be removed. |
| R | Toggle read-only and read-write. The primary folder is always read-write. |

**Box.**

| Key | Action |
|---|---|
| P | Choose another profile or no profile. `example` isn't offered unless active. Applies on restart. |
| L | Set or clear the label. Applies at once. |
| C | Re-run cached secret commands, then offer a restart to use them. |
| T | Save the live conversation as Markdown in the primary folder (section 8.4). |

The menu also shows the full session ID, and staged changes in red.

**Enter** checks the staged changes again and refuses, with a message, if one
has become invalid. Otherwise it stops the container and starts a new one with
the new mounts and profile, **continuing the same conversation** as the same
box. Packages installed in the container and files in `/tmp` are lost. The
restart keeps the profile it ran with, even if the store default has changed
since. If the original command included a prompt, the agent arguments are
dropped with a warning. With nothing staged, Enter closes the menu. **Esc, F1
or Q** discard the staged changes.

When the config folder is a copy, a restart starts a fresh conversation, and
the menu warns about this.

## 7. Sessions and history

### 7.1 Transcript isolation

Each folder has a *transcript folder*: the one the agent uses for the box
path `/work/<folder name>` (under `~/.claude/projects`, pi:
`~/.pi/agent/sessions`). A box sees only its own transcript folder; the rest
of the tree is hidden. The transcript folder depends on the folder's name,
not its full host path. So `claude --resume` on the host, run in the same
folder, doesn't list box sessions (see `adopt` and `move`).

An agent started in another folder inside the box, such as a `-w` worktree,
writes its transcripts to a scratch folder under `~/.local/share/claude-box/`,
where neither the host nor `resume` finds them.

### 7.2 History

Every launch is recorded in `~/.local/share/claude-box/history.json`, shared
by both agents and limited to the newest 100 entries. There's one entry per
box, with the box ID, time, agent, folder, launcher arguments, label and
agent session ID. It never contains resolved secrets. Writing history never
blocks a launch.

- An F1 restart or a `resume` keeps the box, so its entry moves to the top
  with the new arguments. A persistent box's ID comes from its name.
- Several entries can share a conversation, for example when a new box is
  started with `-- --resume <id>`.
- The session ID is recorded while the box runs, so closing the terminal or
  killing the launcher loses nothing.
- History shows a box as running only while it runs, also after a crash. It
  dates each box by when it last closed.
- A box whose config folder is a copy isn't recorded with a session.

### 7.3 Pickers

`resume`, `adopt`, `move` and `transcribe` share a full-screen picker that
needs an interactive terminal. Rows show the age or `running`, label, folder,
agent and a gist: the `/rename` title, else Claude Code's title, else the
first prompt that isn't trivially short, else the arguments.

Where a picker covers several folders, it starts with the current folder's
rows and Tab switches between this folder and all folders. With no rows for
this folder, it starts with all.

## 8. Session commands

### 8.1 `resume`

`resume` lists the history, most recently used first, with one row per
conversation. It shows the exact command that the selected row runs.

- **Enter** prints the command and runs it **in the current folder**. The
  recorded folder is shown only for context. Relative `-m` paths resolve
  against the current folder.
- **e** opens the command in a line editor first, with Tab path completion.
  The user can change the first word between `claude-box` and `pi-box`. A
  recorded command that no longer parses opens directly in the editor.

The command is the recorded arguments, with the entry's current label, plus
the agent's resume flag for the recorded session (`--resume <id>` for Claude
Code, `--session <id>` for pi), unless the arguments already choose a session
(such as `--continue` or `--fork`). Deleting the flag in the editor starts
fresh.

A conversation whose box is still running is listed but can't be picked,
because two boxes would then write the same transcript.

### 8.2 `move`

`move` moves one closed conversation to another folder, for example from one
clone or worktree to another. The picker lists closed conversations whose
transcript exists. Then it asks two numbered questions:

1. Move it to this folder, or another folder (typed, with Tab completion).
2. Replace the old folder, so the box mounts only the new one, or keep the old
   folder as a read-write `-m` mount next to the new one.

The transcript moves to the new transcript folder, and every history entry of
the conversation changes to the new folder, with `-m` paths made absolute.
claude-box prints the `resume` command to use. It refuses the move when a
transcript with that ID already exists in the new transcript folder.

### 8.3 `adopt` (claude-box only)

`adopt` turns a Claude Code session that ran outside a box into a box session.
The picker lists the host's non-box Claude Code sessions (up to 100, newest
first) with their original folder. The chosen transcript and its subagent files
are moved into the current folder's transcript folder, a new box is recorded in
history, and the box starts with `--resume <id>`. Afterwards the session works
like any other box session, and host `claude --resume` no longer lists it. The
box is recorded before it starts, so a failed launch can still be resumed.

### 8.4 `transcribe`

`transcribe` writes a conversation of the current folder, including a running
one, as Markdown to `transcript-<title>-<short session ID>.md` in that folder.
The title is the picker's gist, made safe for filenames. Running it again for
the same conversation updates the same file.

The file has alternating `## User` and `## Assistant` sections. Each tool
call is one bullet line with the tool name and a short hint (command, path,
URL and so on). In an assistant turn, text written between tool calls is
shown as a quote, so the final reply stands out. Thinking, tool output and
injected context are left out. It works for both agents.

## 9. Information for host tools

Each box has a *box state folder* on the host,
`~/.local/share/claude-box/sessions/<box id>/`, mounted in the box at
`/run/claude-box-session` (and for Claude Code also as `~/.claude/sessions`).
It contains:

- `label`: the box's current label;
- `<pid>.json`: the agent's live status. Claude Code writes its own. For pi,
  a launcher-supplied extension writes a file of the same shape with `pid`,
  `sessionId`, `sessionFile`, `cwd`, `kind`, `status` (`busy` or `idle`, busy
  also while pi subagents run), `statusUpdatedAt`, `name` and `firstPrompt`;
- `branches.jsonl` (Claude Code only): the git branches the session created,
  checked out or committed on, one JSON line each with `session`, `folder`
  (host path), `repo` (`owner/name` from the `origin` remote), `branch`, `at`
  and `event` (`created`, `checkout` or `commit`). Only git activity that
  happens during the agent's tool calls, in the box's writable folders, is
  recorded.

When a non-persistent box exits, its branch records are appended to
`~/.local/share/claude-box/branches/<box id>.jsonl`, which is kept, and its box
state folder is removed. A persistent box keeps its folder. Host dashboards
such as workview read these files.

## 10. Persistent boxes (`-n NAME`)

`-n NAME` (or `CLAUDE_BOX_NAME`) creates a container `claude-box-NAME`
(pi: `pi-box-NAME`) that isn't removed when the agent exits. Its files stay
until `docker rm`.

The first run creates it like a normal launch. If the container is stopped, a
later run with the same name starts it again and attaches, without a rebuild,
profile resolution or status bar. The agent reruns with the arguments the
container was created with, which usually means a fresh conversation in the
same container and filesystem. After the first run, the session isn't tracked
in history. If the container is already running, the launch fails with exit
code 1; `claude-box-ps shell` opens a second shell in it.

Mounts, environment and profile are fixed at creation; `-m` on a later run is
ignored with a warning. At each start the box gets fresh MCP tokens and the
current label.

## 11. Git worktrees

### 11.1 `-w`: a fresh worktree in the box (claude-box only)

`-w` passes `-w <folder name>-<YYYYmmdd-HHMMSS>` to Claude Code, which creates
a new worktree inside the box. It needs git 2.48 or later on the host,
because the box writes relative worktree paths; older versions are refused
and an unknown version gives a warning. When run inside a host worktree, `-w`
leaves a stale registration in the host repo, and claude-box warns about
this.

### 11.2 Host worktrees

When the primary folder or a `-m` mount is a linked git worktree, git works in
the box without extra flags, and commits go to the real repository:

- The repo's shared git folder is mounted: at `/gitdir` for the primary
  folder, always writable regardless of other mounts' modes; at
  `/gitdirs/<name>` for a `-m` worktree, with that mount's mode. A git folder
  that's already visible through another mount isn't mounted again.
- Inside the box, the worktree's pointer files are read-only and contain box
  paths. The host's copies stay unchanged.
- A store entry for `/gitdir` changes this: `{"mode": "copy"}` keeps commits
  inside the box, `{"mode": "ro"}` allows reading history only, `null` turns
  it off.

Other worktrees of the same repo look missing inside the box. The image sets
git to never prune worktrees during `git gc`; for an explicit
`git worktree prune`, claude-box warns which host worktrees it would
unregister.

claude-box only warns when a mounted folder is below the repo root, or is a
submodule or a checkout with a separate git folder.

## 12. Stealth mode (`--stealth`, claude-box only)

A stealth box leaves no session trace on the host once it exits, apart from
the traces listed at the end of this section.

- **Read-only mounts.** The primary folder and all store and profile mounts
  are read-only. Only `-m PATH:rw` mounts are writable.
- **In memory.** `~/.claude` is copied into memory at start, without
  transcripts, prompt history and other per-session state. Generated files
  reach the box through the environment instead of host files. Caches,
  `~/.config`, `~/.local`, temp folders and dependency folders are in memory
  too. The rest of the filesystem stays writable, so the agent can install
  packages.
- **Nothing recorded** on the host: no history, box state folder, status bar,
  store change or Keychain cache.
- **No GitHub token** unless the store sets `GITHUB_TOKEN` explicitly.
  Telemetry, error reporting, feedback and other non-essential traffic are
  turned off.
- **Cleanup.** The container and its volumes are removed when the launcher
  exits, however it exits. Each later start removes stealth containers whose
  launcher is gone, for example after a crash or reboot.

Stealth is refused with pi-box, `-n`, `-w`, a profile with `docker_run_args`
(they can add mounts and volumes that outlive the box), and agent arguments
that continue a session (`-c`, `--continue`, `-r`, `--resume`). The exit line
has no resume hint.

Traces that remain: worktree pointer files after a crash, Docker's disk until
the container is removed, the shell history of the launch command, the
terminal scrollback, and whatever the agent sends out.

## 13. pi-box

pi-box behaves like claude-box, with these differences:

- There's no `-w`, `--stealth` or `adopt`, no `~/.claude.json` handling, and
  no subscription login, which pi can't use.
- **API key.** The order is the same as for Claude Code (section 3.5). When
  none gives a key, pi-box uses `primaryApiKey` from `~/.claude.json`, but
  only if the user approved that key in Claude Code's "use this API key?"
  prompt. Otherwise the user logs in with pi's own `/login`.
- When pi-box has a key, it takes precedence over an Anthropic login in pi's
  `auth.json`.
- `ANTHROPIC_MODEL` becomes pi's `--model`, unless the arguments contain
  `--model` or `--provider`.
- A launcher-supplied pi extension reports the session for history, the status
  bar and host tools (section 9). pi's own subcommands (`install`, `remove`,
  `uninstall`, `update`, `list`, `config`, `auth`) run without it, so
  `pi-box -- install ...` behaves like `pi install`.
- **Newline key.** So that Shift+Enter works in terminals that send a bare
  linefeed for it, such as iTerm2, pi-box adds `ctrl+j` to the newline action
  in the host's `~/.pi/agent/keybindings.json` when it's not bound yet. If
  pi-box can't parse that file, it leaves the file unchanged and warns.

## 14. Exit reporting

When a box ends, claude-box prints one line saying why, based on Docker's
events for the container:

| Cause | Line |
|---|---|
| Out of memory | `container was OOM-killed (exit 137)` |
| `docker stop` | `container was stopped from outside with docker stop (exit N)` |
| Signal from outside | `container got SIGX from outside the box (exit N); docker stop/kill, or Docker Desktop shutting down` |
| Normal exit | `agent exited normally (code 0)` |
| Error exit | `agent exited with code N` |
| Signal from inside | `agent got SIGX from inside the box (exit N)` |
| Docker couldn't run it | `docker failed to run the container (code 125)` |

A signal counts as coming from outside only if Docker reported a kill with
that signal, because Docker also reports kills for containers that keep
running.

After any exit other than a normal one, indented lines follow:

- for a signal from inside: likely senders (a tool call, script, hook or MCP
  server), and that `kill 1` or `pkill node` ends the box;
- for out of memory: the Docker VM's memory, other boxes' use, and where to
  raise the limit;
- for outside signals: that the Docker daemon went away, if it did, else the
  candidates (`docker stop` or `kill` from the host, a Docker Desktop restart
  or update, a container manager);
- the last three tool calls with local times, when the transcript is on the
  host;
- how to continue: `claude-box resume`, with the session ID (not in stealth).

## 15. `claude-box-ps`

`claude-box-ps` lists claude-box and pi-box containers and opens shells in
them.

```
claude-box-ps [ls] [-a]              # running boxes; -a includes stopped
claude-box-ps inspect [BOX]          # details and mounts
claude-box-ps shell [BOX] [-- CMD]   # bash -l, or CMD, in the box's folder
```

The list shows name, label, agent, folder, status, uptime and ID, and marks
containers that are removed on exit. `inspect` adds image, host folder and
mounts with their access.

`BOX` matches a container name, a persistent box's name, a folder name, a
label or an ID prefix of at least three characters. When `BOX` is omitted or
ambiguous and there's only one candidate, that candidate is used. Otherwise a
numbered menu appears, or, without a terminal, `claude-box-ps` lists the
candidates and stops.

## 16. Known issues

This section lists current behaviour that the user dislikes or has
considered changing. The items aren't requirements, and the user will decide
on each of them.

- Claude Code's prompt history (up arrow, Ctrl+R), `plans/` and
  `file-history/` are shared by all boxes and projects. The user wants prompt
  history per session.
- Two host folders with the same name share one transcript folder. The user
  has called the per-folder transcript layout broken.
- `-w` sessions can't be resumed or moved, and the status bar may not follow
  them (section 7.1).
- The config folder is mounted read-write by default. The user has said a
  read-only copy of `~/.claude` would be a saner default, and that changes to
  `~/.claude.json` should be kept for inspection rather than discarded.
- Claude Code's `daemon.lock`, `daemon.status.json` and `daemon.log`, at the
  top of `~/.claude` rather than in its `daemon` folder, are shared by all
  boxes.
- Box state folders of persistent boxes are never removed.
