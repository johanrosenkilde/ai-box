package launch

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/docker"
)

const testKey = "sk-test-REALKEY-0123456789abcdef"

// credRig is a rig whose fake harness has a key and an upstream that records
// the key it receives.
type credRig struct {
	*rig
	upstreamKey chan string
}

func newCredRig(t *testing.T, configToml string) *credRig {
	t.Helper()
	r := newRig(t, configToml)
	up := make(chan string, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		up <- req.Header.Get("x-api-key")
		io.WriteString(w, "pong")
	}))
	t.Cleanup(srv.Close)
	r.l.HostEnv["FAKE_API_KEY"] = testKey
	r.l.HostEnv["FAKE_UPSTREAM"] = srv.URL
	return &credRig{rig: r, upstreamKey: up}
}

func envOf(s docker.RunSpec) map[string]string {
	m := map[string]string{}
	for _, kv := range s.Env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

// ping sends a request to the proxy that a container's base URL points at,
// from the host side.
func ping(t *testing.T, baseURL, token string) (int, string) {
	t.Helper()
	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", "http://127.0.0.1:"+u.Port()+"/ping", nil)
	if token != "" {
		req.Header.Set("x-api-key", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestContainerGetsTokenAndBaseURLButNeverTheKey(t *testing.T) {
	r := newCredRig(t, "")
	var spec docker.RunSpec
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		spec = s
		env := envOf(s)
		if code, _ := ping(t, env["FAKE_BASE_URL"], "wrong"); code != 401 {
			t.Errorf("wrong token gave %d", code)
		}
		if code, body := ping(t, env["FAKE_BASE_URL"], env["FAKE_API_KEY"]); code != 200 || body != "pong" {
			t.Errorf("token gave %d %q", code, body)
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	env := envOf(spec)
	if !strings.HasPrefix(env["FAKE_BASE_URL"], "http://host.docker.internal:") {
		t.Errorf("base URL = %q", env["FAKE_BASE_URL"])
	}
	if got := <-r.upstreamKey; got != testKey {
		t.Errorf("the upstream got %q", got)
	}
	everything := strings.Join(spec.Env, "\n") + "\n" + strings.Join(spec.Args, "\n")
	if strings.Contains(everything, testKey) {
		t.Error("the key is in the container's env or arguments")
	}
	if !strings.Contains(r.stderr.String(), "credential: FAKE_API_KEY from the host environment (sk-test…cdef), via proxy") {
		t.Errorf("stderr = %s", r.stderr)
	}
	if strings.Contains(r.stderr.String(), testKey) || strings.Contains(r.stderr.String(), env["FAKE_API_KEY"]) {
		t.Errorf("a secret is in the output: %s", r.stderr)
	}
}

func TestTheTokenIsStableAcrossResumeAndRestart(t *testing.T) {
	r := newCredRig(t, "")
	var tokens []string
	var urls []string
	runs := 0
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		runs++
		env := envOf(s)
		tokens = append(tokens, env["FAKE_API_KEY"])
		urls = append(urls, env["FAKE_BASE_URL"])
		if runs == 1 {
			menuChange(t, r.rig, func(b *box.Box) { b.Title = "x" })
			return 143, nil
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	if _, err := r.l.Resume(context.Background(), ResumeRequest{Box: b.ID}); err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 3 || tokens[0] == "" || tokens[0] != tokens[1] || tokens[1] != tokens[2] {
		t.Fatalf("tokens = %v", tokens)
	}
	if urls[0] != urls[1] {
		t.Errorf("a restart changed the proxy address: %v", urls)
	}
	file := filepath.Join(r.l.Store.Dir(b.ID), TokenFile)
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", info, err)
	}
	data, _ := os.ReadFile(file)
	if strings.TrimSpace(string(data)) != tokens[0] {
		t.Error("the stored token differs")
	}
	if strings.Count(r.stderr.String(), "credential: FAKE_API_KEY") != 2 {
		t.Errorf("the message should appear once per launch:\n%s", r.stderr)
	}
}

func TestProfileEntryReplacesTheHostEnvironmentAndStaysOutOfTheContainer(t *testing.T) {
	r := newCredRig(t, "[profiles.default]\nharness = \"fake\"\n[profiles.default.env]\nFAKE_API_KEY = { command = \"echo profile-key-9876543210\" }\n")
	var spec docker.RunSpec
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		spec = s
		ping(t, envOf(s)["FAKE_BASE_URL"], envOf(s)["FAKE_API_KEY"])
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if got := <-r.upstreamKey; got != "profile-key-9876543210" {
		t.Errorf("the upstream got %q", got)
	}
	if strings.Contains(strings.Join(spec.Env, "\n"), "profile-key") {
		t.Error("the profile's key is in the container")
	}
	if !strings.Contains(r.stderr.String(), "from command echo (profile…3210)") {
		t.Errorf("the message should say where the key came from:\n%s", r.stderr)
	}
}

func TestForwardedKeyNameDoesNotLeakTheKey(t *testing.T) {
	r := newCredRig(t, "[profiles.default]\nharness = \"fake\"\nforward_env = [\"FAKE_*\"]\n")
	var spec docker.RunSpec
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) { spec = s; return 0, nil }
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	for _, kv := range spec.Env {
		if strings.Contains(kv, testKey) {
			t.Errorf("%s", strings.SplitN(kv, "=", 2)[0])
		}
	}
}

func TestNoKeyWarnsAndSetsNothing(t *testing.T) {
	r := newRig(t, "")
	var spec docker.RunSpec
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) { spec = s; return 0, nil }
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	env := envOf(spec)
	if _, ok := env["FAKE_API_KEY"]; ok {
		t.Error("a key variable is set")
	}
	if _, ok := env["FAKE_BASE_URL"]; ok {
		t.Error("a base URL is set")
	}
	if !strings.Contains(r.stderr.String(), "warn: no fake credential found") || !strings.Contains(r.stderr.String(), "ask for a login") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestStealthAndBlankUseTheProxyAndStealthTokenIsRemoved(t *testing.T) {
	for _, req := range []NewRequest{{Stealth: true}, {Blank: true}, {Blank: true, Stealth: true}} {
		r := newCredRig(t, "")
		var env map[string]string
		var tokenFile string
		r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
			if isHelper(s.Args) {
				return 0, nil
			}
			env = envOf(s)
			if code, _ := ping(t, env["FAKE_BASE_URL"], env["FAKE_API_KEY"]); code != 200 {
				t.Errorf("%+v: proxy gave %d", req, code)
			}
			if req.Stealth {
				tokenFile = filepath.Join(StealthStore(r.p).Dir(strings.TrimPrefix(s.Name, "ai-box-")), TokenFile)
				if _, err := os.Stat(tokenFile); err != nil {
					t.Errorf("%+v: stealth token file: %v", req, err)
				}
				if _, err := os.Stat(filepath.Join(r.l.Store.Dir(strings.TrimPrefix(s.Name, "ai-box-")), TokenFile)); err == nil {
					t.Errorf("%+v: the token is in the data folder", req)
				}
			}
			return 0, nil
		}
		if _, err := r.l.New(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		if env["FAKE_API_KEY"] == "" || strings.Contains(strings.Join(r.fake.Calls[len(r.fake.Calls)-1].Args, " "), testKey) {
			t.Errorf("%+v: env = %v", req, env)
		}
		if tokenFile != "" {
			if _, err := os.Stat(tokenFile); err == nil {
				t.Errorf("%+v: the stealth token file was not removed", req)
			}
		}
	}
}

func TestStealthTranscriptIsWrittenByTheHostFromTheVolume(t *testing.T) {
	r := newRig(t, "")
	dest := t.TempDir()
	r.l.Cwd = dest
	var written string
	var werr error
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		script := s.Args[len(s.Args)-1]
		if isHelper(s.Args) {
			if strings.Contains(script, "cp -a /vol/state/. /host/") {
				var src string
				for _, a := range s.Args {
					if rest, ok := strings.CutPrefix(a, "type=bind,source="); ok {
						src = strings.SplitN(rest, ",", 2)[0]
					}
				}
				b := stealthBox(t, r)
				os.MkdirAll(filepath.Join(src, ".fake"), 0o755)
				os.WriteFile(filepath.Join(src, ".fake", b.SessionID+".jsonl"), []byte(`{"role":"user","text":"secret words"}`+"\n"), 0o644)
				if !strings.Contains(strings.Join(s.Args, " "), "label ai-box.data="+r.l.Scope()) && !strings.Contains(strings.Join(s.Args, " "), "ai-box.data="+r.l.Scope()) {
					t.Errorf("the helper has no scope label: %v", s.Args)
				}
			}
			return 0, nil
		}
		b := stealthBox(t, r)
		written, werr = StealthTranscript(ctx, r.fake, r.p, r.l.Host, b, dest)
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{Stealth: true, Blank: true, Title: "t"}); err != nil {
		t.Fatal(err)
	}
	if werr != nil {
		t.Fatal(werr)
	}
	data, err := os.ReadFile(written)
	if err != nil || !strings.Contains(string(data), "secret words") || filepath.Dir(written) != dest {
		t.Fatalf("%s: %v\n%s", written, err, data)
	}
	if left, _ := filepath.Glob(filepath.Join(r.p.RunDir("*"), "transcript-*")); len(left) != 0 {
		t.Errorf("temporary copies left: %v", left)
	}
}

// StealthBox loads the single stealth box of the rig from the stealth store.
func stealthBox(t *testing.T, r *rig) *box.Box {
	t.Helper()
	all, err := StealthStore(r.p).List()
	if err != nil || len(all) != 1 {
		t.Fatalf("stealth boxes = %v, %v", all, err)
	}
	return all[0]
}
