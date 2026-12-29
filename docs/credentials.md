# ai-box: model credentials

This document designs how ai-box supplies a harness with model credentials of
more than one kind: provider API keys, as today, and subscription logins such
as Claude Pro and Max. It extends section 4.5 of `docs/design.md` (the
credential proxy) and the `Credentials` part of the adapter interface in
section 6.1. 
The rules from section 4.5 stay in force. The real credential never enters the
container in any form, because the model's shell can read anything the harness
can read. The container gets a per-box token and the address of a proxy on the
host, and the proxy puts the real credential into each request.

## 1. Facts

Each fact says where it comes from. "Docs" means the Claude Code documentation
at code.claude.com (pages `authentication`, `env-vars`, `llm-gateway`,
`llm-gateway-protocol`, `legal-and-compliance`), read on 2026-12-29. "Binary"
means strings in the Claude Code 2.1.358 binary of the image
`ai-box-claude:2.1.358-6411333bac82`. "Probe" means a run of that binary in a
container without network, pointed at a local fake server through
`ANTHROPIC_BASE_URL`, with placeholder credentials only. "Host" means
attributes (never values) of the user's Keychain and file names on the Mac.

### 1.1 Claude Code

| Fact | Status |
|---|---|
| Claude Code stores a claude.ai login in the macOS Keychain. With `CLAUDE_CONFIG_DIR` set, the Keychain entry is specific to that folder. When the Keychain refuses a write, and on Linux, it uses `~/.claude/.credentials.json` (mode 0600). | Verified: docs. |
| The default Keychain item has the service `Claude Code-credentials` and the account of the macOS user. A second item `Claude Code-write-check` exists. There is no `~/.claude/.credentials.json` on the host. | Verified: host. |
| The host item was modified on 2026-12-29, two days after it was created, which fits a renewal that writes a rotated token back. | Inferred from host attributes. |
| Reading `Claude Code-credentials` from another program shows a Keychain access prompt. | Inferred: claude-box read this item and prompted at most once per launch (`claude-box.md`). Not tested here. |
| The same item also holds MCP OAuth tokens, which claude-box copied without refresh tokens. | Verified: `claude-box.md`. |
| The Claude desktop app keeps its own login, encrypted with Electron's safe storage (Keychain item `Claude Safe Storage`), in `oauth:tokenCache` and `oauth:tokenCacheV2` of `~/Library/Application Support/Claude/config.json`. It doesn't read `ANTHROPIC_API_KEY` or `apiKeyHelper`. | Verified: host (key names and value type only) and docs. |
| A refresh token works once: the exchange replaces it. | Verified: docs (`CLAUDE_CODE_OAUTH_REFRESH_TOKEN`). |
| Claude Code serialises its own renewals with lock files in the config folder (`.oauth_refresh.lock`), and reports "another Claude Code process is refreshing it" when a renewal collides. | Verified: binary and docs (error reference). |
| A claude.ai login has a hard end date. Using Claude Code doesn't extend it, and once it has passed the login "cannot be renewed". `claude auth status --text` shows the date. | Verified: docs and binary. |
| An access token lasts some hours. | Inferred: the docs say most keyless Console sign-ins end "within eight hours"; no figure is documented for claude.ai logins. |
| The authorize and token endpoints are on `claude.com`/`claude.ai` and `platform.claude.com` (`/v1/oauth/token`), with a fixed public client ID in the binary. | Verified: binary. Not needed by the recommended design. |
| `claude setup-token` runs the same browser flow as `/login`, prints a one-year OAuth token and stores nothing. The token is meant for `CLAUDE_CODE_OAUTH_TOKEN`. It needs a Pro, Max, Ultra, Team or Enterprise plan. It can't start Remote Control or fetch claude.ai connectors, and its scope is inference only. | Verified: docs and binary ("env-var and setup-token sessions default to user:inference only"). |
| Precedence: cloud provider, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY`, `apiKeyHelper`, `CLAUDE_CODE_OAUTH_TOKEN`, Anthropic profiles, then the `/login` subscription. | Verified: docs. |
| `CLAUDE_CODE_OAUTH_TOKEN` takes precedence over the Keychain login and is used for the whole session. | Verified: docs. |
| With `ANTHROPIC_BASE_URL` set and an OAuth credential, Claude Code sends inference to the base URL with `Authorization: Bearer <token>` and an `anthropic-beta` list that contains `oauth-2025-04-20`. A gateway must forward both, or the upstream answers 401. | Verified: docs and probe. |
| With `CLAUDE_CODE_OAUTH_TOKEN` set to an ai-box token (`ai-box-<hex>-ai-box-token`), Claude Code accepts it without a format check and sends it as above. It shows no API-key approval question. | Verified: probe (`claude -p`). |
| With `ANTHROPIC_AUTH_TOKEN` instead, Claude Code sends `Authorization: Bearer` without `oauth-2025-04-20` and without `extended-cache-ttl-2025-04-11`. | Verified: probe. |
| Besides `/v1/messages`, the base URL receives `HEAD /api/hello`. The binary also contains account endpoints such as `/api/oauth/profile`, `/api/oauth/usage` and `/api/claude_cli/bootstrap`. Whether an interactive session sends these to the base URL or straight to `api.anthropic.com` is unknown. With a custom base URL, the organisation policy isn't fetched. | Verified: probe and docs for the first and last part. Unknown for the account endpoints (section 9). |

### 1.2 Terms of use

The Claude Code legal page says that OAuth authentication is for subscribers
and supports "ordinary use of Claude Code and other native Anthropic
applications". Third-party developers may not offer a claude.ai login or route
requests through subscription credentials on behalf of their users, and
"developers may not collect, store, or intermediate Claude.ai credentials or
session tokens — sign-in to a Claude account must complete through
Anthropic's own flow". The page doesn't prevent "an end user from signing in
to the unmodified Claude Code binary with their own Claude subscription",
including when a platform hosts Claude Code. Anthropic enforced the ban on
third-party harnesses from January 2026 (press reports; not checked against a
primary source).

Two consequences for the design:

- Only the Claude Code adapter offers a Claude subscription. pi can use an
  Anthropic API key, but ai-box doesn't offer pi a Claude subscription, even
  though pi itself supports one.
- A proxy that holds the user's subscription token is closer to the line than
  a proxy that holds an API key. The recommended design keeps the sign-in in
  Anthropic's own flow and the requests in the unmodified binary, but ai-box
  still stores the token. Section 9 asks the user to decide whether that's
  acceptable.

### 1.3 Other harnesses

| Fact | Status |
|---|---|
| pi reads `ANTHROPIC_API_KEY`, `OPENAI_API_KEY` and `GEMINI_API_KEY`, and also `ANTHROPIC_OAUTH_TOKEN` and `ANTHROPIC_AUTH_TOKEN`. Its `/login` stores API keys and OAuth tokens in `auth.json` in its agent folder (`~/.pi/agent/auth.json`), and OAuth tokens renew automatically. Logins exist for ChatGPT (Codex), GitHub Copilot, Claude, and in some versions Google. A provider's base URL is set with `baseUrl` in `models.json`. | Verified: pi docs. Whether pi's Anthropic provider reads `ANTHROPIC_BASE_URL` is not verified. |
| Codex signs in with ChatGPT (subscription) or an API key. It stores the login in `~/.codex/auth.json` or the OS credential store (`cli_auth_credentials_store` = `file`, `keyring`, `auto`, `ephemeral`), renews tokens during use, and supports `codex login --device-auth`. Custom model providers can use the ChatGPT login through a proxy (`requires_openai_auth`), and `chatgpt_base_url` exists. | Verified: OpenAI docs. The ChatGPT access token is a JWT that Codex inspects, and renewal goes to `auth.openai.com`: inferred from public sources. |
| Gemini CLI uses `GEMINI_API_KEY` or a Google login stored in `~/.gemini/oauth_creds.json`. The API-key base URL can be set with `GOOGLE_GEMINI_BASE_URL`. The Google login talks to `cloudcode-pa.googleapis.com`, and was reportedly withdrawn for individual accounts in June 2026. | Partly verified: Cloudflare's gateway docs for the base URL. The rest comes from third-party sources. |

## 2. Requirements

1. A profile can use an API key (work) or a Claude subscription (private).
2. ai-box never logs out, or otherwise disturbs, a host login of Claude Code
   or the Claude app. Other users run Claude Code on the host, so this holds
   even when the host renews its login while boxes run.
3. The real credential never enters the container.
4. Several boxes can run at once on one credential.
5. Stealth and blank boxes use the same mechanism.
6. A launch never waits on the network, except when a credential must be
   renewed (design.md priority 6).
7. The core stays harness-agnostic. What is provider-specific is hardcoded in
   the adapter.

## 3. Options

### (a) Share the host login and renew it

The proxy reads the host's `Claude Code-credentials`, renews it when it
expires and writes the result back.

- **Host logout risk: high.** Each renewal rotates the refresh token. ai-box
  would have to take Claude Code's internal lock and write Claude Code's
  internal format, both undocumented and liable to change in any release. A
  missed lock logs out one side. The Claude app has its own login and isn't
  affected, but the host CLI is.
- **Mid-session expiry:** handled by ai-box.
- **Concurrent boxes:** need a lock shared with the host CLI.
- **Other costs:** a Keychain prompt per launch; ai-box reimplements
  Anthropic's OAuth client with Claude Code's client ID, which the terms in
  section 1.2 rule out; the hard end date still forces a periodic login.

Rejected.

### (b) Read the host's current access token and leave renewal to the host

- **Host logout risk: none**, as ai-box never renews.
- **Mid-session expiry: fails.** The access token lasts hours, and only a host
  Claude Code session renews it. This user never runs Claude Code on the host,
  so a box would stop working within hours. The Claude app's login can't
  substitute, because it is encrypted for the app alone.
- **Concurrent boxes:** fine; each launcher re-reads the item.
- **Other costs:** a Keychain prompt per read; ai-box still intermediates a
  session token.

Rejected.

### (c) ai-box holds its own login

ai-box obtains a credential of its own once per machine, through
`ai-box login claude`, and stores it in the Keychain under its own item. The
host login is never read or written. There are two variants.

**(c1) Its own refresh-token family.** ai-box runs `claude auth login` in a
throwaway container with an empty config folder, keeps the resulting access
and refresh token, and renews them itself.

- **Host logout risk: none**, as the family is separate (inferred; Anthropic
  doesn't document how many concurrent families one account may hold).
- **Mid-session expiry:** ai-box renews. Renewal needs Anthropic's token
  endpoint and Claude Code's client ID, which is again a reimplementation of
  Anthropic's client.
- **Concurrent boxes:** need one renewal owner across launcher processes
  (section 5.3).
- **Hard end date:** a new `ai-box login claude` every few weeks or months.

**(c2) A long-lived token from `claude setup-token`.** ai-box runs the
unmodified `claude setup-token` in a throwaway container and stores the
one-year token it prints. The box gets `CLAUDE_CODE_OAUTH_TOKEN` set to its
proxy token, and the proxy replaces `Authorization` with the real token.

- **Host logout risk: none.** There is no refresh token, so nothing rotates.
- **Mid-session expiry:** only after a year. ai-box knows the creation date
  and warns at launch from 30 days before the end.
- **Concurrent boxes:** trivial, because the value never changes. Each
  launcher reads it once at launch.
- **Stealth boxes:** unchanged; the proxy is the same for every box.
- **Offline:** nothing to renew, so a launch never waits.
- **Limits:** inference scope only. Remote Control and claude.ai connectors
  don't work in the box, which suits a box anyway. Account endpoints
  (`/api/oauth/usage` and similar) may not work (section 9).
- **Terms:** the sign-in is Anthropic's own flow in the unmodified binary,
  and the requests come from the unmodified binary. ai-box stores the token,
  which is the open point in section 1.2.

### (d) Let the harness log in inside the box

The box has no ai-box credential. The user runs `/login` inside the box, and
the harness keeps the login in the box's private state. This is the current
fallback when no key is found.

- **Host logout risk: none.**
- **Credential isolation: none.** The login, refresh token included, is in
  the container and readable by the model's shell. A stealth box loses it at
  exit, and each box logs in separately.
- **Terms:** plainly allowed.

Kept as the fallback.

### (e) Hand the real `setup-token` value to the box

What the Claude Code docs intend for CI and containers. It is simple and
allowed, but breaks requirement 3. Rejected; (c2) is this option with the
proxy in front.

### Summary

| | Host logout risk | Mid-session expiry | Concurrent boxes | Credential in box | Login effort |
|---|---|---|---|---|---|
| (a) share and renew | high | handled | shared lock with host | no | none, Keychain prompts |
| (b) read host token | none | box stops within hours | fine | no | needs a host session |
| (c1) own refresh family | none | handled by ai-box | ai-box lock | no | per login lifetime |
| (c2) own `setup-token` | none | after a year, warned | trivial | no | once a year |
| (d) log in inside box | none | harness renews | separate logins | yes | per box |

## 4. Recommendation

Use **(c2)** for Claude subscriptions, keep **(d)** as the fallback, and keep
API keys as they are.

- `ai-box login claude` runs `claude setup-token` from the current Claude
  image in a throwaway container without mounts. The user completes the
  browser flow; the container can't receive the browser's callback, so the
  user pastes the code that the browser shows, which Claude Code supports.
  Claude Code then prints the token, and the user pastes it into a hidden
  prompt of ai-box. ai-box doesn't read the container's output. The same
  prompt serves users who ran `claude setup-token` on the host.
- The token is stored in the login Keychain as a generic password with service
  `ai-box: claude subscription` and account `default` (the login name), written and read through
  `/usr/bin/security` so that ai-box's own reads don't prompt. Non-secret
  metadata (creation date, account email from the login output when shown)
  goes in the item's comment. On Linux the store is a 0600 file under the
  ai-box data folder.
- In subscription mode the Claude adapter sets `CLAUDE_CODE_OAUTH_TOKEN` to
  the box token and `ANTHROPIC_BASE_URL` to the proxy. It removes
  `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` and `apiKeyHelper` from what the
  box sees, because they rank above `CLAUDE_CODE_OAUTH_TOKEN`. The proxy
  injects `Authorization: Bearer <token>` and forwards `anthropic-beta`
  unchanged, as it does today.
- When the upstream answers 401 to a subscription request, the launcher
  prints a host-side message once (`claude subscription token was refused;
  run "ai-box login claude"`). After a new login, running proxies pick up the
  new value on their next request, so the box doesn't need a restart.

(c1) stays designed but unbuilt. The core abstraction keeps room for it,
because Codex with a ChatGPT login has no long-lived token and would need it.

## 5. Abstraction

### 5.1 What lives where

The core owns everything that doesn't depend on the provider:

- the **store** of credentials that ai-box obtained (Keychain, or a file on
  Linux), separate from the secret sources of design.md section 4.2, which
  stay the way to read keys that the user keeps elsewhere;
- **resolution**: which credential a profile uses, and the launch message;
- the **proxy**: the box-token check, header injection, streaming, and a key
  that can change while the proxy runs;
- **injection modes**: base-URL mode and intercept mode (design.md 4.5);
- the **renewal owner** for refreshable credentials: one lock per credential
  across all launcher processes;
- the plumbing of `ai-box login`: a throwaway container from the harness
  image with a terminal attached.

Each adapter hardcodes what is specific to its provider: the credential kinds
it accepts, their environment variable names, upstream URLs, header format,
how to run its login and read the result, how to renew a refreshable
credential, and any file that the harness needs in the box to believe it is
logged in.

### 5.2 Go sketch

```go
package harness

// CredentialKind is one way in which the harness can authenticate to its
// provider, for example "api-key" or "subscription".
type CredentialKind struct {
    ID    string // "api-key", "subscription"; used in config.toml
    Label string // "Anthropic API key", "Claude subscription"

    // EnvSources are the variables, in the profile's env and then in the
    // host environment, that can supply the value. Empty for kinds that only
    // come from `ai-box login`.
    EnvSources []string // "ANTHROPIC_API_KEY"

    // Login obtains the credential through the provider's own flow. Nil for
    // kinds that only come from EnvSources.
    Login LoginFunc

    // Renewable is true when the credential expires and Renew can refresh it.
    Renewable bool
    Renew     func(ctx context.Context, c cred.Secret) (cred.Secret, error)

    Upstream Upstream
    Inject   Injection
    Box      BoxSide
}

type Upstream struct {
    URL      string // "https://api.anthropic.com"
    EnvURL   string // host variable that replaces URL, "ANTHROPIC_BASE_URL"
    Hostname string // for intercept mode
}

// Injection is how the proxy puts the real value into a request.
type Injection struct {
    Header string // "x-api-key", "Authorization", "x-goog-api-key"
    Prefix string // "Bearer " for Authorization
    Extra  func(c cred.Secret) map[string]string // provider headers, e.g. an account ID
}

// BoxSide is what the container sees.
type BoxSide struct {
    Route      Route    // base-URL or intercept mode, as today
    TokenEnv   string   // receives the box token: "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"
    Unset      []string // variables removed from the box: "ANTHROPIC_AUTH_TOKEN"
    // Files are generated from the box token, for harnesses that read a
    // login file rather than a variable (Codex's auth.json).
    Files func(boxToken string) (map[string][]byte, error)
}

// LoginFunc runs the provider's login in env.Container and returns the
// credential. It never writes the value to the terminal or a log.
type LoginFunc func(ctx context.Context, env LoginEnv) (cred.Secret, error)

// The adapter interface replaces Credentials() []Credential with:
//     CredentialKinds() []CredentialKind // in order of preference for "auto"
```

```go
package cred

// Ref identifies one stored credential.
type Ref struct {
    Harness string // "claude"
    Kind    string // "subscription"
    Login   string // "default", or a name for a second account
}

type Secret struct {
    Value   string    // what the proxy injects
    Refresh string    // renewable kinds only; never leaves the host
    Expiry  time.Time // zero when unknown
    Meta    Meta      // non-secret, shown in messages
}

type Meta struct {
    Created time.Time
    Account string // for example an email, when the login shows one
}

type Store interface {
    Get(r Ref) (Secret, bool, error)
    Put(r Ref, s Secret) error
    Delete(r Ref) error
    List() ([]Ref, error) // for `ai-box login --list`; no values
}

// Owner is the single renewer of one renewable credential across all
// launchers. Current returns a value valid for at least min, and renews it
// under a lock file in the cache folder, re-reading the store after taking
// the lock so that only one launcher renews.
type Owner interface {
    Current(ctx context.Context, min time.Duration) (Secret, error)
    Refused(ctx context.Context, value string) // after an upstream 401
}
```

The proxy gets a function in place of a fixed key, `Key func(ctx) (string,
error)`. For a static kind the function returns a value read at launch, which
`ai-box login` can replace through the store. For a renewable kind it calls
`Owner.Current`.

### 5.3 Renewal owner

Only renewable kinds need this, and none is built yet. Each running box has
its own launcher process, so the owner is a lock, not a process: a launcher
that needs a fresh value takes an exclusive `flock` on
`<cache>/credentials/<harness>-<kind>-<login>.lock`, re-reads the store, and
renews only when the stored value is still near expiry. Other launchers block
on the lock and then read the new value. A renewal that fails for lack of
network keeps the old value until its expiry and retries with backoff. A
renewal that the provider refuses marks the credential as needing a new
login, and every launcher reports that once.

### 5.4 Mapping

| Harness and kind | Value | Obtained by | Box sees | Upstream | Header | Base URL | Notes |
|---|---|---|---|---|---|---|---|
| Claude, API key | static | `ANTHROPIC_API_KEY` in the profile or host env | `ANTHROPIC_API_KEY` = box token | `api.anthropic.com` | `x-api-key` | `ANTHROPIC_BASE_URL` | Built. Verified. |
| Claude, subscription | static, one year | `ai-box login claude` → `claude setup-token` | `CLAUDE_CODE_OAUTH_TOKEN` = box token | `api.anthropic.com` | `Authorization: Bearer` | `ANTHROPIC_BASE_URL` | Verified by probe for inference. |
| pi, Anthropic key | static | `ANTHROPIC_API_KEY` | `ANTHROPIC_API_KEY` = box token | `api.anthropic.com` | `x-api-key` | `baseUrl` in a generated `models.json`, or `ANTHROPIC_BASE_URL` | Base URL route not verified. |
| pi, Claude subscription | not offered | | | | | | Anthropic's terms (1.2). |
| pi, its own OAuth logins (ChatGPT, Copilot) | renewable | pi's `/login` in a throwaway container | a generated `auth.json` with placeholders | per provider | `Authorization: Bearer` | `baseUrl` in `models.json` | Later. Needs `Renew` per provider. |
| Codex, API key | static | `OPENAI_API_KEY` | `OPENAI_API_KEY` = box token | `api.openai.com/v1` | `Authorization: Bearer` | a custom provider in a generated `config.toml` | Inferred. |
| Codex, ChatGPT login | renewable | `codex login --device-auth` with `cli_auth_credentials_store = "ephemeral"` or a private `CODEX_HOME` | a generated `auth.json` with a placeholder JWT and no refresh token | `chatgpt.com/backend-api/codex` | `Authorization: Bearer`, plus an account header | `chatgpt_base_url` or `requires_openai_auth` | Inferred. Codex decodes the JWT, so the placeholder must look like one. Renewal goes to `auth.openai.com`; if Codex tries that itself, intercept mode is needed. |
| Gemini CLI, API key | static | `GEMINI_API_KEY` | `GEMINI_API_KEY` = box token | `generativelanguage.googleapis.com` | `x-goog-api-key` | `GOOGLE_GEMINI_BASE_URL` | Partly verified. |
| Gemini CLI, Google login | renewable | Gemini CLI's login in a throwaway container | a generated `oauth_creds.json` with placeholders | `cloudcode-pa.googleapis.com` | `Authorization: Bearer` | unknown | Reportedly withdrawn for individuals. |

The table shows what to abstract and what to hardcode:

- **Abstract**: static versus renewable values, the store, the renewal lock,
  the proxy with a changing key, the box token, the two injection modes, and
  "variable or generated file" as the way the box learns the box token.
- **Hardcode in the adapter**: variable names, upstream URLs, header formats,
  extra headers, the login command and how to read its output, the renewal
  endpoint and client ID, and the shape of any generated file.
- **Don't abstract yet**: multiple upstreams per kind (Codex's ChatGPT login
  may need two) and per-provider renewal. Both wait for a second adapter that
  needs them.

## 6. Configuration

A profile chooses the kind with one key. It is inherited like other keys.

```toml
[profiles.work]
harness = "claude"
credential = "api-key"          # ANTHROPIC_API_KEY from env or the profile

[profiles.work.env]
ANTHROPIC_API_KEY = { command = "security find-generic-password -s work-anthropic -w" }

[profiles.private]
harness = "claude"
credential = "subscription"     # the token from `ai-box login claude`
# login = "default"             # a second account would use another name
```

Values are the adapter's kind IDs, plus two that every adapter accepts:

- `auto` (the default): the first kind, in the adapter's order, whose value is
  available. For Claude Code the order is the subscription, then the API key,
  so that API credit isn't spent while a subscription is available.
- `none`: no proxy. The harness asks for a login inside the box (option (d)).

A profile that asks for a kind whose value is missing stops the launch with a
message that says how to get it. `auto` with nothing available launches with a
warning, as today. The kind is chosen at every launch, resume and F1 restart,
so a resumed box follows its profile.

Launch messages:

```
credential: ANTHROPIC_API_KEY from the host environment (sk-ant-…abcd), via proxy
credential: Claude subscription (login "default", created 2026-12-29, ends 2027-12-29), via proxy
warning: the Claude subscription token ends in 12 days; run "ai-box login claude"
error: profile "private" uses a Claude subscription, but there is no login; run "ai-box login claude"
warning: no Claude credential found; the harness will ask for a login inside the box
```

Commands:

- `ai-box login <harness> [<kind>] [--name <login>] [--status]`: obtains and
  stores a credential. The kind defaults to the adapter's only loginable kind.
- `ai-box logout <harness> [<kind>] [--name <login>]`: deletes it from the
  store. It can't revoke a `setup-token` token; the message says so.
- `ai-box login --list`: lists stored credentials with their metadata, never
  their values.

## 7. Failure behaviour

| Situation | Behaviour |
|---|---|
| Upstream answers 401 to an injected subscription token | The response passes to the harness unchanged. The launcher prints the host-side message once per launch. |
| `ai-box login` runs while boxes use the old token | Running proxies read the new value on their next request. |
| Token within 30 days of its end | Warning at every launch. |
| Token past its end | The launch stops for `credential = "subscription"`; `auto` falls through to the next kind with a warning. |
| Network down at launch | No effect, because nothing is renewed. |
| Keychain locked (SSH session) | The launch stops with a message that the Keychain is locked. ai-box doesn't fall back to a file on macOS. |
| The box token reaches the proxy after the launcher has exited | Connection refused, as today. |

## 8. Changes to the existing design

- `harness.Credential` becomes `harness.CredentialKind`, and `Credentials()`
  becomes `CredentialKinds()`.
- `credproxy.Config.Key` becomes a function, so the value can change while
  the proxy runs. `SetKey` already covers profile changes.
- The Claude adapter approves the box token in `customApiKeyResponses` only
  in API-key mode.
- A new `internal/cred` package holds the store and, later, the renewal
  owner.
- design.md section 16 lists "the subscription login" as left out. That entry
  is replaced by a reference to this document once it is accepted.

## 9. Decisions and open points

Decisions by the user:

1. **Terms.** The recommended design is accepted: `ai-box login claude`
   obtains a one-year token through `claude setup-token`, ai-box stores it in
   the macOS Keychain under its own item, and the per-box proxy injects it. The
   real token never enters the container.
2. **Default order.** `credential = "auto"` prefers the subscription over the
   API key when both are available.
3. **Several accounts.** One subscription account for now. The store is shaped
   so that more can be added (`Ref.Login`), and there is no selection UI.
4. **pi.** pi is offered the API key only, not a Claude subscription.
5. **Login capture.** The user runs `ai-box login claude`. ai-box runs the
   unmodified `claude setup-token` in a throwaway container (`--rm`, no host
   mounts, interactive terminal), and the user pastes the resulting token into
   a hidden prompt in ai-box. ai-box doesn't read the token from the
   container's output. It checks the shape loosely, stores the token, and
   prints only a masked form. `ai-box login claude --status` shows whether a
   token is stored and an estimate of its end. `ai-box logout claude` removes
   it.

All of section 9's decisions are implemented; the account-endpoint question
is answered in section 10.

## 10. Probe: which endpoints Claude Code calls

The probe ran the Claude Code 2.1.358 binary of `ai-box-claude:2.1.358-6411333bac82`
in short-lived containers (`--rm`, no host mounts) on an internal Docker
network without a route out. A fake server in a second container on that
network answered `ANTHROPIC_BASE_URL` over plain HTTP. It was also the
container's DNS server, answered every name with its own address, and served
HTTPS for the Anthropic hostnames with a throwaway CA that the client trusted.
So every request, including those that bypass the base URL, reached the fake
server. `CLAUDE_CODE_OAUTH_TOKEN` held a placeholder box token, and the fake
server answered HTTPS requests other than `/hello` with 401, as Anthropic does
for a token it doesn't know. Both `claude -p hi` and an interactive session
(driven through a pty: a prompt, `/usage`, `/status`) were run.

| Endpoint | Sent to | Authorization |
|---|---|---|
| `POST /v1/messages?beta=true` | the base URL | `Bearer` box token, `anthropic-beta` with `oauth-2025-04-20` |
| `HEAD /api/hello` | the base URL | none |
| `GET /api/hello` (interactive only) | `api.anthropic.com` | none |
| `GET /v1/oauth/hello` (interactive only) | `platform.claude.com` | none |
| `GET /api/claude_cli/bootstrap` | `api.anthropic.com` | `Bearer` box token |
| `POST /api/eval/sdk-<id>` (feature flags) | `api.anthropic.com` | `Bearer` box token |
| `GET /api/directory/server-urls` | `api.anthropic.com` | none |
| `POST /api/event_logging/v2/batch` | `api.anthropic.com` | with and without the box token |
| `GET /claude-code-releases/plugins/.../latest` (interactive only) | `downloads.claude.ai` | none |

Findings:

- Only inference (`/v1/messages`) and `HEAD /api/hello` follow the base URL.
  `/api/oauth/profile` and `/api/oauth/usage` were not called at all, also not
  by `/usage` and `/status`. `/usage` says "No usage limits to show for this
  sign-in".
- The other requests go straight to the real hosts. With the box token they
  get 401 from Anthropic. Claude Code carries on: the prompt gets its answer,
  and no warning, login screen or "token revoked" message appears in the
  session. The box token is meaningless to Anthropic, so nothing leaks.
- These requests are feature flags, the bootstrap data, and telemetry. Stealth
  boxes already turn off telemetry and non-essential traffic.
- The interactive start checks reachability of `api.anthropic.com/api/hello`
  and `platform.claude.com/v1/oauth/hello`. With a `.claude.json` that has
  `hasCompletedOnboarding`, a failure of that check shows no screen. Without
  it, the onboarding screen appeared, with a connection error when `/hello`
  returned 401. ai-box always writes `hasCompletedOnboarding` into the box's
  `.claude.json`.
- The base-URL mode is therefore enough for normal use, and intercept mode is
  not needed for the subscription. Features that need the feature-flag or
  bootstrap data from Anthropic see defaults.
