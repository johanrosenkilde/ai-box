# ai-box: implementation plan

This plan is for the model that implements ai-box. Read `docs/design.md`
first; it is the specification. The milestones below are ordered so that each
one builds on tested code from the ones before it. Finish a milestone,
including its tests, before starting the next.

## 1. Working rules

- Work on the current branch. Make one or more commits per milestone, with a
  message that says what the milestone adds.
- Run `scripts/check.sh` before every commit. It must pass.
- Keep decisions in pure functions that return values (specs, plans, lists)
  and keep side effects behind the interfaces in the design
  (`docker.Runner`, `secret.Source`, `github.TokenProvider`,
  `harness.Adapter`). If a function is hard to test, split it.
- Never read or write the real `~/.local/share/ai-box`, `~/.config/ai-box`
  or `~/.cache/ai-box` from a test. Tests set `AI_BOX_DATA`, `AI_BOX_CONFIG`
  and `AI_BOX_CACHE` to `t.TempDir()` folders.
- Never commit secrets. `claude-box-sessions/` is ignored by git and contains
  a real API key in `claude-box-config/claude-box/profiles.json`. Only scrubbed
  extracts may go into `testdata/` (section 3.2).

## 2. When to stop and ask

Stop, write down what you found, and ask the user when:

- A harness doesn't behave as the design says. For example, a flag like
  `--resume` doesn't exist, or the session files are somewhere else.
- A test can only pass if you weaken what it checks.
- The design is ambiguous on something that affects `box.json`, the config
  file format or the CLI syntax. These are hard to change later.
- Docker Desktop on macOS behaves differently from what the design assumes,
  for example around mounts, UIDs or volumes.
- A milestone needs a dependency that isn't listed in the design.

Don't stop for naming, internal structure or wording of messages. Make a
choice and keep going.

## 3. The testing loop

### 3.1 Commands

| Command | What it runs |
|---|---|
| `go test ./...` | All unit, contract, golden and CLI script tests. No Docker needed. Must run in under a minute. |
| `go test ./... -run X -update` | Rewrites golden files for the tests that match `X`. Review the diff before committing. |
| `scripts/test-docker.sh` | Real-Docker tests (`go test -tags docker ./test/integration/...`) against the dedicated test daemon `ai-box-test-dind`. The first run pulls `docker:dind` and builds the images inside it, later runs reuse them. The daemon requires mutual TLS with certificates that the script generates under `/tmp/ai-box-test/dind-tls`, and it is stopped when the script ends, unless `AI_BOX_TEST_KEEP_DIND=1` is set (safe only because of the TLS). `scripts/test-docker.sh stop` stops the daemon and `reset` removes it and its image cache. Running the tagged tests without the script is refused by the test guard. |
| `scripts/check.sh` | `gofmt -l` (must print nothing), `go vet ./...`, `go test ./...` with `HOME` set to a sandbox folder of sentinel files. The script fails when a test changed or created anything in it. |

Tests never reach the user's real folders or tmux servers. The test guard
(design section 15.1) makes `paths`, `tmux` and `HostInfo` refuse anything
outside the temp folder, so a test that needs a data, config or cache folder, a
home folder or a tmux socket folder creates it with `t.TempDir()` or
`testutil.Isolate`. A tmux socket folder is a short folder from
`os.MkdirTemp("", "x")`, because socket paths are limited to about 100 bytes.

### 3.2 Fixtures

Fixtures are synthetic. They are never derived from real sessions, because
real transcripts contain personal data. Each fixture is a folder
`testdata/claude/<name>/` with a `fixture.json` (the expected `session_id` and
`title`) and a `state/.claude/projects/-work-proj/` folder holding minimal
hand-written JSONL transcripts:

- Session and message IDs are fresh random UUIDs; agent and tool-result names
  are invented.
- All text is neutral placeholder text, all timestamps are from a fixed
  invented date, and the working folder is `/work/proj`.
- Only the record types, field names and shapes that the adapter reads are
  present.

The fixtures are:

- `simple`: a short session with an `ai-title`.
- `custom-title`: a `custom-title` record after an `ai-title`.
- `no-title`: no title records, so the title comes from the first prompt
  that has enough words. Injected and `isMeta` records come first.
- `subagents`: a sidecar folder with `subagents/` (a sidechain transcript and
  its `meta.json`) and `tool-results/`.
- `continued`: two sessions linked by a `continued-in` record.
- `bash-only`: only bash-mode and local-command records, so there is no title
  and no message.
- `bash-then-prompt`: bash-mode records followed by a real prompt.

`TestTestdataHasNoSecrets` in `internal/testutil` walks `testdata/` and fails
on any `sk-ant-` string other than `sk-ant-REDACTED`, and on any
`/Users/johan`.

### 3.3 Test layers

1. **Unit tests**: table-driven tests of pure functions. Most tests are
   these.
2. **Adapter contract tests**: `internal/harness/contract` has
   `RunContract(t, adapter, fixtures)`, which every adapter's test calls. It
   checks that `Session` finds the session, `Title` returns the expected
   title, `Messages` returns the expected roles and texts (compared with a
   golden file), and `Command` gives the expected argv for a new box and a
   resume.
3. **Golden tests**: `LaunchSpec` values, the `docker run` argv, composed
   prompts and CLI output are compared with files in `testdata/golden/`.
   Golden files must not contain the test's temp folder paths; replace them
   with `$DATA`, `$CACHE` and so on before comparing.
4. **CLI script tests**: `testscript` scripts in `internal/cli/testdata/script/*.txtar`
   run the real `ai-box` binary against temporary folders with a fake
   `docker` (`internal/tools/fakedocker`, selected with `AI_BOX_DOCKER`). The
   fake records each call as a JSON line in `$FAKEDOCKER_LOG`, and its exit
   codes and outputs can be set through environment variables.
5. **Integration tests**: `test/integration`, behind the `docker` build tag
   and run by `scripts/test-docker.sh`, which sets `AI_BOX_DOCKER_TESTS=1` and
   points `DOCKER_HOST` at the test daemon (design section 15.1). They build the real images and run real
   containers with the fake harness (`internal/harness/fake`). The fake
   harness is a small shell script in a test image that writes a transcript
   in a simple JSON lines format and exits with a chosen code. Real Claude
   Code or pi runs need an API key and are only done by hand.
6. **End-to-end tests of the binary**: `test/integration/binary_test.go`
   builds `cmd/ai-box` and runs it against the test daemon with `AI_BOX_*`
   overrides, `AI_BOX_TEST=1` and temporary folders. One build is the plain binary, which must
   register exactly the `claude` adapter (`ai-box internal harnesses`). The
   other is built with the tag `aiboxfake`, which makes `cmd/ai-box` also
   import the fake adapter, and runs `ai-box new --plain` and
   `ai-box resume --plain` with the fake harness. Users never get the fake
   adapter, because only that tag registers it. A plain unit test in
   `cmd/ai-box` also checks the registration without Docker.

## 4. Milestones

Each milestone lists what to build, the tests to write, and when it is done.
"Done" always includes a passing `scripts/check.sh` and a commit.

### M0. Skeleton

Build: `go.mod` (module `github.com/johanrosenkilde/ai-box`, Go 1.23 or later),
`cmd/ai-box/main.go` with a cobra root command that prints usage,
`scripts/check.sh`, `internal/paths` with the `AI_BOX_*` overrides.

Tests: `internal/paths` returns the defaults and honours each override.

Done: `go build ./...` and `scripts/check.sh` pass.

### M1. Box store

Build: `internal/box`: the `Box` type matching design section 3.2, `Store`
with `Create`, `Load`, `Save` (atomic rename), `List`, `Lock` (flock, non-
blocking, error when held), `IsRunning`, `WriteRunning`, `ClearRunning`.
ID prefix lookup with a minimum of four characters.

Tests: round-trip of `box.json`; a higher `schema` refuses writes; `List`
order by `last_active_at`; a second `Lock` on the same box fails; a lock held
by a dead process isn't reported as running; prefix lookup with zero, one and
several matches.

Done: all of the above pass.

### M2. Config and profiles

Build: `internal/config`: parse `config.toml`, resolve a profile chain into a
`Resolved` value with env entries, forward list, mounts, prompt, image
settings and harness. `false` removes inherited entries. Unknown keys are
errors in the chosen chain. `internal/secret` with the `env`, `file` and
`command` kinds, `optional`, and the two-minute command timeout.

Tests: layering order (built-in, top level, root parent to child);
`false` for env and mounts; cycle and missing-parent errors; unknown keys in
the chosen chain versus other profiles; each secret kind, including a command
that fails, times out and prints nothing; error messages never contain the
value (test with a value like `SECRET123`).

Done: `ai-box profiles` prints each profile with its parent, harness, the
variable names and mount targets it sets, and invalid profiles with their
error. A golden test covers the output.

### M3. Mount plan and policy

Build: `internal/mount` (box path naming with clash resolution, validation of
duplicates and missing paths, the `:rw` suffix) and `internal/policy`.
`mount.Plan(box, resolved, adapterMounts, policy)` returns the full list.

Tests: naming clashes (`~/a/x` and `~/b/x`); duplicate host paths; relative
paths from a given working folder; all four blank and stealth combinations
from the table in design section 7 (primary folder, modes, which mounts
exist); a profile `file` mount with `--blank` is an error; a profile `rw`
mount with `--stealth` is an error; explicit `-m` mounts, including
`-m PATH:rw` in stealth, are allowed; harness config mounts stay in blank
boxes; `command` and `env` mount sources pass both checks; dependency folder
detection.

Done: a golden file per policy combination.

### M4. Docker runner and launch spec

Build: `internal/docker` with the `Runner` interface, the exec
implementation, and a Go fake that records calls. `internal/launch`:
`BuildSpec(...) LaunchSpec` and `LaunchSpec.RunArgs() []string`.
`internal/tools/fakedocker`.

Tests: golden `docker run` argv for a normal box, a blank box, a stealth box
(the stealth volume instead of state mounts), a profile with `privileged` and `docker_run_args`;
env contains only forwarded and profile variables, even when the test sets
other variables in the process environment.

Done: the argv goldens are reviewed and committed.

### M5. Claude adapter

Build: `internal/harness` (interface, registry, shared types),
`internal/harness/contract`, `internal/harness/claude`, the fixtures from
section 3.2.

Tests: the contract test on every fixture; `InitState` on a sample
`.claude.json` (trust, MCP copy, key approval); `Mounts` with a fake host
`~/.claude` that contains symlinks and plugins; `continued-in` following; the
fallback to the newest transcript.

`claude --session-id` and `--resume` are verified to exist. `InitState`
takes the box and the host info (with the API key), and `Command` uses the
launch context's `SessionID`.

Done: contract tests pass for all fixtures.

### M6. Images

Build: `assets/docker/base.Dockerfile`, `assets/docker/claude.Dockerfile`,
`assets/docker/entrypoint.sh`, `internal/image`: content-hash tags, writing
build contexts from embedded assets to `<cache>/build`, building only missing
tags, pruning old tags, `images.json`, the profile layer, and the
`base_dockerfile` config key. The harness layer and the entrypoint must follow
the base image contract in design section 8.1: no `apt`, `apk` or other
package manager, and the user is created by writing `/etc/passwd` and
`/etc/group` directly.

Tests (unit, with the fake runner): no build when all tags exist; a changed
Dockerfile gives a new tag; the profile hash changes when a context file
changes; pruning keeps two previous tags; `base_dockerfile` replaces the
embedded base and its content changes the base tag; `claude.Dockerfile` and
`entrypoint.sh` contain no `apt`, `apk`, `useradd` or `adduser`.
Tests (integration): build base and claude images; `claude --version` runs
in the container as the host UID; `python3`, `uv`, `node`, `tsc` and `rg`
exist; the entrypoint works for a UID and GID that differ from the test
runner's. Alternative base: `test/integration/testdata/alpine-base.Dockerfile`
is a minimal Alpine image that installs only `nodejs`, `npm`, `bash`, `sudo`
and `git`. With it set as `base_dockerfile`, the claude harness layer builds,
and `claude --version` runs as the host UID.

Done: both test sets pass. Record the build time of an unchanged launch
(should be well under a second).

### M7. New box and resume, without tmux

Build: `ai-box new --plain` and `ai-box resume --plain` through the launch
sequence in design section 10. Exit reporting (section 13). Removal of
leftover containers. `internal/harness/fake` and its test image.

Tests (script, fake docker): `ai-box --plain` creates a box, runs docker with
the expected argv and removes the container; a second resume of a box that is
running fails; exit codes are passed through; ai-box's own errors exit with
2; the exit report line for each cause.
Tests (integration, fake harness): new, exit, resume; the transcript is
under `boxes/<id>/state`; the resume argv contains the session.

Done: you can run `ai-box --plain` by hand in a test folder and resume it.

### M7b. Harness status

Build: `assets/docker/ai-box-status` (the script hooks call), copied in by
the harness layer; the `status/` folder and its mount; `StatusHooks` in the
Claude adapter (generated `--settings` file with `UserPromptSubmit`, `Stop`
and `SessionStart` hooks) and in the fake adapter; the launcher's five-second
poll with correction and heartbeat; `stopped` at exit; the stale-file sweep;
`running` and `state` in `ai-box ls --json`; `last_active_at` on status
changes (design section 3.4).

Tests:
- The hook script, run in a temp folder with `busy` and then `idle`, writes
  valid JSON with the documented schema, changes `since` only when `state`
  changes, and replaces the file with a rename.
- The poll, with a fake clock and a fake `Status()`: a `busy` file with an
  adapter status of `idle` is corrected to `idle`; `checked` advances on
  every poll even when nothing else changes; `last_active_at` changes only on
  a state change.
- The launcher writes `stopped` after a normal exit, an error exit and a
  cancelled context.
- The sweep: a `busy` file for a box whose lock is free is rewritten to
  `stopped` by any ai-box command; a file for a box whose lock is held is
  left alone.
- `ai-box ls --json` golden output for a running box with a fresh `checked`,
  a running box with a stale `checked`, and a stopped box.
- Claude adapter: golden generated settings file.
- Stealth entry (design section 3.4): the entry holds only the documented
  fields while the box runs, the launcher removes the folder on exit, and the
  sweep removes the folder of a stealth box whose lock is free. `ai-box ls`
  lists a running stealth box and never a stopped one.
- Integration (fake harness): the status file changes from `busy` to `idle`
  inside a real container, and is `stopped` after exit.

An integration test checks that `--settings` adds hooks without replacing
the user's `settings.json` (it runs `claude -p` without credentials, which
stops after the SessionStart hooks).

Done: tests pass. A manual run of a real Claude box shows `busy` while it
works, `idle` after the reply, and `idle` after Esc within five seconds.

### M8. Prompt composition

Build: `internal/prompt`, assets `base.md` and `claude.md`, `@`-import
resolution for the host `CLAUDE.md`.

Tests: golden composed prompts with and without host file, with profile
parts along a chain, with `omit`; the mount list is present even with
`omit = ["base"]`; imports, including a missing one and a cycle.

Done: goldens are reviewed and committed.

### M9. Environment and GitHub token

Build: built-in forwarding, git identity, `internal/github` with the
`gh auth token` provider, the token file, and the git credential helper
config.

Tests: only named variables reach the spec; the provider is skipped when the
profile sets `GITHUB_TOKEN`; stealth gets no token by default; the credential
helper is set for `https://github.com` only (integration: `git config
--get-urlmatch credential.helper https://example.com` is empty).

Done: tests pass.

### M10. Missing mounts and the line editor

Build: `internal/ui/lineedit` with Tab path completion, the missing-mount
prompt (design section 12).

Tests: completion results for a temp folder tree (unique prefix, several
candidates, `~`); the prompt logic as a function that takes the answers as
input, covering each option and the primary folder; the non-terminal error.

Done: tests pass, and a manual check of the prompt in a terminal works.

### M10b. Repo

Build: `internal/repo` with URL normalisation and `Detect` (design
section 3.5); the `repo` property in `box.json`; detection at launch, at
resume and when the box exits; an exported `Launcher.RefreshRepo` that M12
calls at each F1 restart.

Tests: table tests of URL normalisation (ssh, scp-like, `ssh://` with a port,
https with credentials, with and without `.git` and a trailing slash, nested
groups, upper-case host); detection against temp git repos made in the test
(no remote, `origin`, another remote only, `origin` among several, a
subfolder, a folder outside git); the stored repo is kept when the folder is
missing; a launcher test where a remote is added while the box runs and the
box has the new repo after exit; a blank box has no repo.

Done: tests pass.

### M11. Picker, ls, show, search, transcribe

Build: `internal/ui/picker`, `ls` (extending the M7b command with the repo
column, `--repo NAME` and `--folder PATH`, where `.` means the current folder's repo or
the current folder), `show`, `search` (interactive
and `--json`, same filters), `transcribe`, `rm`, `resume` without arguments
and with `--last`. There is no `--here` flag. The picker starts with the boxes
of the current repo when there are any, and with all boxes otherwise.

Tests: golden `ls` and `show` output (text and `--json`) for a store with a
few boxes made from fixtures; search matches and snippets; headless search
output without a terminal; transcript Markdown golden per fixture; picker
model tests (filtering, Tab between this repo and all, the start view)
using bubbletea's
model update functions, without a real terminal.

Done: tests pass.

### M12. tmux, status bar and F1 menu

Build: `internal/tmux` (generated config, private server, popup binding),
`ai-box internal status`, `ai-box internal menu`, the restart request and the
launcher's restart loop.

Tests: golden tmux config; status line output; menu model tests for each key,
staged changes; launcher loop with the fake runner:
a restart request leads to a second `Run` with the new mounts and resume
args.
Integration: start a box with the fake harness in a detached tmux session, add
a mount the way the menu's apply function does (`Store.Update` and
`launch.RequestRestart`), check the second container's mounts and that it
resumes the same session. The tmux tests use a private socket per test and
skip when tmux 3.2 or later is missing.
Manual check in a real Claude box: a folder added with F1 is trusted after
the restart, so Claude Code doesn't ask about it. `InitState` trusts `/work`
and the box path of each mount at creation; if Claude Code doesn't treat
folders under a trusted `/work` as trusted, the restart must update
`.claude.json` with the new box paths.

Done: tests pass, and a manual run shows the status bar and menu.

### M13. pi adapter

First, run pi in its harness image by hand, make a short session, and write
down where pi stores sessions, what they look like and which resume flag it
uses. Compare with design section 6.3, and stop and ask if it differs. Then
make fixtures from that session (scrubbed the same way) and build the adapter,
the pi extension and the image layer.

Tests: contract tests; the `--model` rule; integration: the pi image doesn't
contain `claude`, and the claude image doesn't contain `pi`.

Done: contract and integration tests pass.

### M14. Stealth

Build: the remaining stealth behaviour (no `box.json`, the per-box stealth
volume, cleanup of container and volume on any exit, startup sweep of stealth
containers and volumes whose launcher is gone, telemetry env from the
adapter).

`mount.Plan` already rewrites the state mounts into the stealth volume with
`volume-subpath`. This milestone creates the volume and fills it with the
initial harness state before the first run.

The launcher takes the box lock, then creates the minimal stealth entry
(`Store.CreateStealthEntry`), writes the status file through the same poll as
other boxes, and removes the entry on exit with `Store.RemoveStealthEntry`.

Tests (fake runner): the launcher creates the volume with the box ID label
and fills it before the first `Run`; an F1 restart reuses the same volume and resumes the
same session; the volume is removed after a normal exit, an error exit and a
cancelled context; the startup sweep removes a labelled volume whose launcher
is gone and keeps one whose launcher process is alive.
Tests: script test that a stealth run leaves the data folder unchanged;
integration: writes to the primary folder fail inside the container, the
container is gone after the launcher is killed and a new launcher starts.

Done: tests pass. If this milestone needed changes outside `policy`,
`launch` and the adapters' `Env` and `Mounts`, write down why in the commit
message.

### M15. Background harness updates

Build: `ai-box internal update`, detached start, `update_interval`,
`--update`, offline fallback.

Tests: with a fake clock and a fake `LatestVersion`: no check before the
interval, a background check after it, `images.json` unchanged when a build
fails, foreground build on first use.

Done: tests pass.

### M16. Move

Build: `Relocate` in the Claude adapter (and later pi), `ai-box move` with
`--keep-old` and the question asked in a terminal (design section 9).

Tests: `Relocate` on a fixture moves the transcript, sidecar folder and memory
folder to the new encoded path, and the contract test then finds the session
there; `Relocate` refuses when the target already holds the same session ID;
`move` to a folder with the same name changes only the host path; `move` to a
folder with another name changes the box path and calls `Relocate`;
`--keep-old` adds the old folder as an `rw` mount; `move` detects the repo
again for the new folder; `move` refuses a running
box and a blank box. Script test: after `move`, `ai-box resume` runs docker
with the new mount and the resume argv for the same session.

Done: tests pass.

### M17. Importer

Build: `cmd/ai-box-import` and `internal/importer` (design section 14).

Tests use synthetic fixtures built in the test code, never the real sample
copy. They check that history entries become boxes with the
right folder, mounts and profile; orphans are skipped without `--map` and
imported with it; a second run imports nothing; `--dry-run` writes nothing.
A box whose folder exists gets its repo from `repo.Detect`. After import,
`ai-box ls` shows the boxes and the Claude adapter finds their sessions and
titles.

Done: tests pass. Then tell the user the tool is ready to run on the real
`claude-box-sessions/` folder; don't run it on real data yourself.

## 5. Order and parallel work

M0 to M7 and then M7b must be done in order. After M7b, M8 to M10b are
independent of each other. M11 needs M10b. M12 needs M10 and M11. M13 needs M5
to M7. M14 needs M7 and M9. M15 needs M6. M16 needs M5, M7 and M10b. M17 needs
M5, M10b and M11.
