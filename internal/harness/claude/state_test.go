package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/credproxy"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/mount"
)

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestInitState(t *testing.T) {
	home := t.TempDir()
	hostJSON := `{
	  "hasCompletedOnboarding": true,
	  "userID": "u1",
	  "primaryApiKey": "must-not-be-copied",
	  "projects": {
	    "/Users/test/code/x": {"mcpServers": {"s": {"command": "srv"}}, "enabledMcpjsonServers": ["a"], "allowedTools": ["Bash"], "hasTrustDialogAccepted": false},
	    "/Users/test/code/lib": {"mcpServers": {"l": {"command": "lib"}}},
	    "/Users/test/other": {"mcpServers": {"o": {}}}
	  }
	}`
	os.WriteFile(filepath.Join(home, ".claude.json"), []byte(hostJSON), 0o600)
	state := filepath.Join(t.TempDir(), "state")
	b := &box.Box{
		Primary: box.Mount{Host: "/Users/test/code/x", Box: "/work/x", Mode: "rw"},
		Mounts:  []box.Mount{{Host: "/Users/test/code/lib", Box: "/work/lib", Mode: "ro"}},
	}
	err := (&Adapter{}).InitState(state, b, harness.HostInfo{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(state, ".claude")); err != nil {
		t.Fatalf(".claude missing: %v", err)
	}
	info, _ := os.Stat(filepath.Join(state, ".claude.json"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode())
	}
	cfg := readJSON(t, filepath.Join(state, ".claude.json"))
	if cfg["userID"] != "u1" || cfg["hasCompletedOnboarding"] != true {
		t.Fatalf("host settings not copied: %v", cfg)
	}
	if _, ok := cfg["primaryApiKey"]; ok {
		t.Fatalf("primaryApiKey was copied")
	}
	projects := cfg["projects"].(map[string]any)
	for _, p := range []string{"/work", "/work/x", "/work/lib"} {
		pr, ok := projects[p].(map[string]any)
		if !ok || pr["hasTrustDialogAccepted"] != true {
			t.Errorf("%s not trusted: %v", p, projects[p])
		}
	}
	x := projects["/work/x"].(map[string]any)
	if !reflect.DeepEqual(x["mcpServers"], map[string]any{"s": map[string]any{"command": "srv"}}) ||
		!reflect.DeepEqual(x["enabledMcpjsonServers"], []any{"a"}) {
		t.Errorf("MCP settings not copied: %v", x)
	}
	if _, ok := x["allowedTools"]; ok {
		t.Errorf("only MCP settings should be copied")
	}
	if _, ok := projects["/Users/test/other"]; ok || len(projects) != 3 {
		t.Errorf("host projects leaked: %v", projects)
	}
	if _, ok := cfg["customApiKeyResponses"]; ok {
		t.Errorf("InitState approved a key")
	}
}

func readFile(t *testing.T, p string) string {
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInitStateWithoutHostFile(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	b := &box.Box{Primary: box.Mount{Host: "/h/work", Box: "/work/blank", Mode: "rw"}, Blank: true}
	if err := (&Adapter{}).InitState(state, b, harness.HostInfo{Home: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	cfg := readJSON(t, filepath.Join(state, ".claude.json"))
	if cfg["hasCompletedOnboarding"] != true {
		t.Fatalf("cfg = %v", cfg)
	}
	if _, ok := cfg["customApiKeyResponses"]; ok {
		t.Fatalf("no key, so nothing to approve")
	}
}

func TestApproveKeyIsIdempotent(t *testing.T) {
	cfg := map[string]any{}
	approveKey(cfg, "")
	if len(cfg) != 0 {
		t.Fatalf("cfg = %v", cfg)
	}
	approveKey(cfg, "short-key")
	approveKey(cfg, "short-key")
	resp := cfg["customApiKeyResponses"].(map[string]any)
	if len(resp["approved"].([]any)) != 1 {
		t.Fatalf("approved = %v", resp["approved"])
	}
}

func TestMounts(t *testing.T) {
	home := t.TempDir()
	claude := filepath.Join(home, ".claude")
	dotfiles := filepath.Join(home, "dotfiles")
	os.MkdirAll(filepath.Join(claude, "skills"), 0o755)
	os.MkdirAll(filepath.Join(claude, "plugins", "cache"), 0o755)
	os.MkdirAll(filepath.Join(dotfiles, "agents"), 0o755)
	os.MkdirAll(filepath.Join(dotfiles, "skill-a"), 0o755)
	os.WriteFile(filepath.Join(dotfiles, "settings.json"), []byte("{}"), 0o644)
	// settings.json and agents are symlinks; one skill is a symlink; commands
	// is dangling; keybindings.json is missing.
	os.Symlink(filepath.Join(dotfiles, "settings.json"), filepath.Join(claude, "settings.json"))
	os.Symlink(filepath.Join(dotfiles, "agents"), filepath.Join(claude, "agents"))
	os.Symlink(filepath.Join(dotfiles, "skill-a"), filepath.Join(claude, "skills", "skill-a"))
	os.Symlink(filepath.Join(dotfiles, "nothing"), filepath.Join(claude, "commands"))

	state := filepath.Join(t.TempDir(), "state")
	ms, err := (&Adapter{}).Mounts(harness.LaunchContext{StateDir: state, Host: harness.HostInfo{Home: home}})
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(p string) string { r, _ := filepath.EvalSymlinks(p); return r }
	type row struct {
		host, box, mode string
		kind            mount.Kind
	}
	var got []row
	for _, m := range ms {
		got = append(got, row{m.Host, m.Box, m.Mode, m.Kind})
	}
	want := []row{
		{filepath.Join(state, ".claude"), "/home/user/.claude", "rw", mount.KindState},
		{filepath.Join(state, ".claude.json"), "/home/user/.claude.json", "rw", mount.KindState},
		{resolve(filepath.Join(dotfiles, "settings.json")), "/home/user/.claude/settings.json", "ro", mount.KindConfig},
		{resolve(filepath.Join(claude, "skills")), "/home/user/.claude/skills", "ro", mount.KindConfig},
		{resolve(filepath.Join(dotfiles, "skill-a")), "/home/user/.claude/skills/skill-a", "ro", mount.KindConfig},
		{resolve(filepath.Join(dotfiles, "agents")), "/home/user/.claude/agents", "ro", mount.KindConfig},
		{resolve(filepath.Join(claude, "plugins")), "/home/user/.claude/plugins", "ro", mount.KindConfig},
		{resolve(filepath.Join(claude, "plugins")), filepath.Join(home, ".claude", "plugins"), "ro", mount.KindConfig},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mounts differ:\n got %v\nwant %v", got, want)
	}
}

func TestPrepareLaunchTrustsCurrentMounts(t *testing.T) {
	state := t.TempDir()
	start := `{"userID": "u1", "projects": {"/work": {"hasTrustDialogAccepted": false, "allowedTools": ["Bash"]}, "/work/old": {"hasTrustDialogAccepted": true}}}`
	path := filepath.Join(state, ".claude.json")
	os.WriteFile(path, []byte(start), 0o600)
	b := &box.Box{
		Primary: box.Mount{Host: "/h/x", Box: "/work/x", Mode: "rw"},
		Mounts:  []box.Mount{{Host: "/h/lib", Box: "/work/lib", Mode: "ro"}, {Host: "/h/docs", Box: "/work/docs", Mode: "rw"}},
	}
	if err := (&Adapter{}).PrepareLaunch(harness.LaunchContext{Box: b, StateDir: state}); err != nil {
		t.Fatal(err)
	}
	cfg := readJSON(t, path)
	if cfg["userID"] != "u1" {
		t.Errorf("other settings lost: %v", cfg)
	}
	projects := cfg["projects"].(map[string]any)
	for _, p := range []string{"/work", "/work/x", "/work/lib", "/work/docs", "/work/old"} {
		pm, _ := projects[p].(map[string]any)
		if pm["hasTrustDialogAccepted"] != true {
			t.Errorf("%s isn't trusted: %v", p, pm)
		}
	}
	if pm := projects["/work"].(map[string]any); pm["allowedTools"] == nil {
		t.Errorf("project settings lost: %v", pm)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
}

func TestAdapterRefusesAHostHomeOutsideTheTempFolder(t *testing.T) {
	host := harness.HostInfo{Home: "/home/someone"}
	b := &box.Box{ID: "x", Primary: box.Mount{Host: t.TempDir(), Box: "/work/p"}}
	if err := (&Adapter{}).InitState(t.TempDir(), b, host); err == nil {
		t.Error("InitState read the host's .claude.json")
	}
	if _, err := (&Adapter{}).Mounts(harness.LaunchContext{StateDir: t.TempDir(), Host: host}); err == nil {
		t.Error("Mounts offered the host's .claude folder")
	}
	if path, _ := (&Adapter{}).HostPrompt(host); path != "" {
		t.Errorf("HostPrompt = %q", path)
	}
	if err := host.Check(); err == nil || !strings.Contains(err.Error(), "test guard") {
		t.Errorf("Check = %v", err)
	}
}

func TestPrepareLaunchApprovesTheTokenAndDropsOldOnes(t *testing.T) {
	state := t.TempDir()
	old, _ := credproxy.NewToken()
	tok, _ := credproxy.NewToken()
	start := `{"customApiKeyResponses":{"approved":["theusersown1234567890",` + strconvQuote(old[len(old)-20:]) + `],"rejected":["x"]}}`
	os.WriteFile(filepath.Join(state, ".claude.json"), []byte(start), 0o600)
	b := &box.Box{Primary: box.Mount{Host: "/h/x", Box: "/work/x", Mode: "rw"}}
	lc := harness.LaunchContext{Box: b, StateDir: state, CredentialKind: KindAPIKey, BoxToken: tok}
	for i := 0; i < 2; i++ {
		if err := (&Adapter{}).PrepareLaunch(lc); err != nil {
			t.Fatal(err)
		}
	}
	cfg := readJSON(t, filepath.Join(state, ".claude.json"))
	resp := cfg["customApiKeyResponses"].(map[string]any)
	want := []any{"theusersown1234567890", tok[len(tok)-20:]}
	if !reflect.DeepEqual(resp["approved"], want) {
		t.Errorf("approved = %v, want %v", resp["approved"], want)
	}
	if !reflect.DeepEqual(resp["rejected"], []any{"x"}) {
		t.Errorf("rejected = %v", resp["rejected"])
	}
	if strings.Contains(readFile(t, filepath.Join(state, ".claude.json")), tok) {
		t.Errorf("the full token was written")
	}
}

func strconvQuote(s string) string { return `"` + s + `"` }

func TestPrepareLaunchInSubscriptionModeApprovesNoKeyAndSkipsOnboarding(t *testing.T) {
	state := t.TempDir()
	old, _ := credproxy.NewToken()
	tok, _ := credproxy.NewToken()
	start := `{"customApiKeyResponses":{"approved":["theusersown1234567890",` + strconvQuote(old[len(old)-20:]) + `]}}`
	os.WriteFile(filepath.Join(state, ".claude.json"), []byte(start), 0o600)
	b := &box.Box{Primary: box.Mount{Host: "/h/x", Box: "/work/x", Mode: "rw"}}
	lc := harness.LaunchContext{Box: b, StateDir: state, CredentialKind: KindSubscription, BoxToken: tok}
	if err := (&Adapter{}).PrepareLaunch(lc); err != nil {
		t.Fatal(err)
	}
	cfg := readJSON(t, filepath.Join(state, ".claude.json"))
	resp := cfg["customApiKeyResponses"].(map[string]any)
	if !reflect.DeepEqual(resp["approved"], []any{"theusersown1234567890"}) {
		t.Errorf("approved = %v", resp["approved"])
	}
	if cfg["hasCompletedOnboarding"] != true {
		t.Errorf("hasCompletedOnboarding = %v", cfg["hasCompletedOnboarding"])
	}
	if strings.Contains(readFile(t, filepath.Join(state, ".claude.json")), tok) {
		t.Error("the token was written")
	}
}

func TestCredentialKinds(t *testing.T) {
	kinds := (&Adapter{}).CredentialKinds()
	if len(kinds) != 2 || kinds[0].ID != KindSubscription || kinds[1].ID != KindAPIKey {
		t.Fatalf("kinds = %+v", kinds)
	}
	sub, key := kinds[0], kinds[1]
	if sub.Header != "Authorization" || sub.Route.KeyEnv != "CLAUDE_CODE_OAUTH_TOKEN" || !sub.Stored || sub.Env != "" {
		t.Errorf("subscription = %+v", sub)
	}
	if !reflect.DeepEqual(sub.Unset, []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"}) {
		t.Errorf("subscription unsets %v", sub.Unset)
	}
	if key.Header != "x-api-key" || key.Route.KeyEnv != "ANTHROPIC_API_KEY" || key.Env != "ANTHROPIC_API_KEY" || key.Stored {
		t.Errorf("api key = %+v", key)
	}
	if sub.Route.BaseURLEnv != "ANTHROPIC_BASE_URL" || key.Route.BaseURLEnv != "ANTHROPIC_BASE_URL" {
		t.Error("the base URL variable differs")
	}
	if got := sub.Login.Command; !reflect.DeepEqual(got, []string{"claude", "setup-token"}) {
		t.Errorf("login command = %v", got)
	}
}

func TestCheckSubscriptionToken(t *testing.T) {
	good := "tok-oat01-" + strings.Repeat("aB3_-", 10)
	if err := checkSubscriptionToken(good); err != nil {
		t.Errorf("good token: %v", err)
	}
	for _, bad := range []string{"", "short", good + " extra", good + "\n" + good, "\"" + good + "\""} {
		if err := checkSubscriptionToken(bad); err == nil || len(bad) > 10 && strings.Contains(err.Error(), bad) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
