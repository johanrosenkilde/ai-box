package launch

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/cred"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness/fake"
)

const (
	subToken = "sub-REALTOKEN-0123456789abcdef"
	// FakeLifetimeForTest is the lifetime of the fake adapter's stored token.
	FakeLifetimeForTest = fake.FakeLifetime
)

var subNow = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

// subRig is a rig with a stored subscription token and an upstream that
// records the credential headers it receives.
type subRig struct {
	*rig
	store *cred.FileStore
	got   chan [2]string // x-api-key and Authorization
	code  int            // the upstream's status
}

func newSubRig(t *testing.T, configToml string, created time.Time) *subRig {
	t.Helper()
	r := newRig(t, configToml)
	sr := &subRig{rig: r, got: make(chan [2]string, 16), code: 200}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sr.got <- [2]string{req.Header.Get("x-api-key"), req.Header.Get("Authorization")}
		w.WriteHeader(sr.code)
		io.WriteString(w, "pong")
	}))
	t.Cleanup(srv.Close)
	r.l.HostEnv["FAKE_UPSTREAM"] = srv.URL
	r.l.Clock = func() time.Time { return subNow }
	sr.store = &cred.FileStore{Dir: t.TempDir()}
	r.l.Creds = sr.store
	if !created.IsZero() {
		sr.put(t, subToken, created)
	}
	return sr
}

func (r *subRig) put(t *testing.T, value string, created time.Time) {
	t.Helper()
	if err := r.store.Put(cred.Ref{Harness: "fake", Kind: "subscription", Login: "default"}, cred.Secret{Value: value, Created: created}); err != nil {
		t.Fatal(err)
	}
}

// launchEnv runs a new box and returns the container's spec.
func (r *subRig) launchEnv(t *testing.T, ping func(env map[string]string)) (docker.RunSpec, error) {
	t.Helper()
	var spec docker.RunSpec
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		spec = s
		if ping != nil {
			ping(envOf(s))
		}
		return 0, nil
	}
	_, err := r.l.New(context.Background(), NewRequest{})
	return spec, err
}

func bearerPing(t *testing.T, env map[string]string) {
	t.Helper()
	u := env["FAKE_BASE_URL"]
	port := u[strings.LastIndex(u, ":")+1:]
	req, _ := http.NewRequest("GET", "http://127.0.0.1:"+port+"/ping", nil)
	req.Header.Set("Authorization", "Bearer "+env["FAKE_OAUTH_TOKEN"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func assertNoSecret(t *testing.T, spec docker.RunSpec, stderr string, secrets ...string) {
	t.Helper()
	everything := strings.Join(spec.Env, "\n") + "\n" + strings.Join(spec.Args, "\n") + "\n" + stderr
	for _, s := range secrets {
		if strings.Contains(everything, s) {
			t.Errorf("the secret %q is in the container spec or the output", s)
		}
	}
}

func TestAutoPrefersTheSubscriptionAndTheBoxOnlyGetsTheToken(t *testing.T) {
	r := newSubRig(t, "", subNow.Add(-24*time.Hour))
	r.l.HostEnv["FAKE_API_KEY"] = testKey
	spec, err := r.launchEnv(t, func(env map[string]string) { bearerPing(t, env) })
	if err != nil {
		t.Fatal(err)
	}
	h := <-r.got
	if h[1] != "Bearer "+subToken || h[0] != "" {
		t.Errorf("upstream credentials = %v", h)
	}
	env := envOf(spec)
	if env["FAKE_OAUTH_TOKEN"] == "" || env["FAKE_OAUTH_TOKEN"] == subToken || !strings.HasSuffix(env["FAKE_OAUTH_TOKEN"], "-ai-box-token") {
		t.Errorf("box token = %q", env["FAKE_OAUTH_TOKEN"])
	}
	if _, ok := env["FAKE_API_KEY"]; ok {
		t.Error("the API key variable is set in subscription mode")
	}
	assertNoSecret(t, spec, r.stderr.String(), subToken, testKey)
	want := `credential: fake subscription (login "default", created 2026-12-28, ends 2027-04-07), via proxy`
	if !strings.Contains(r.stderr.String(), want) {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestSubscriptionModeRemovesAForwardedAPIKey(t *testing.T) {
	r := newSubRig(t, "[profiles.default]\nharness = \"fake\"\nforward_env = [\"FAKE_*\"]\n[profiles.default.env]\nFAKE_API_KEY = { command = \"echo profile-key-9876543210\" }\n", subNow)
	r.l.HostEnv["FAKE_API_KEY"] = testKey
	spec, err := r.launchEnv(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := envOf(spec)["FAKE_API_KEY"]; ok {
		t.Error("a real API key reached the container")
	}
	assertNoSecret(t, spec, r.stderr.String(), subToken, testKey, "profile-key-9876543210")
}

func TestAPIKeyProfileIgnoresTheStoredSubscription(t *testing.T) {
	r := newSubRig(t, "[profiles.default]\nharness = \"fake\"\ncredential = \"api-key\"\n", subNow)
	r.l.HostEnv["FAKE_API_KEY"] = testKey
	spec, err := r.launchEnv(t, func(env map[string]string) { ping(t, env["FAKE_BASE_URL"], env["FAKE_API_KEY"]) })
	if err != nil {
		t.Fatal(err)
	}
	if h := <-r.got; h[0] != testKey || h[1] != "" {
		t.Errorf("upstream credentials = %v", h)
	}
	if _, ok := envOf(spec)["FAKE_OAUTH_TOKEN"]; ok {
		t.Error("the subscription variable is set")
	}
	assertNoSecret(t, spec, r.stderr.String(), subToken, testKey)
}

func TestAutoFallsBackToTheAPIKeyWithoutALogin(t *testing.T) {
	r := newSubRig(t, "", time.Time{})
	r.l.HostEnv["FAKE_API_KEY"] = testKey
	spec, err := r.launchEnv(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := envOf(spec)
	if env["FAKE_API_KEY"] == "" || env["FAKE_API_KEY"] == testKey {
		t.Errorf("env = %v", env)
	}
	if strings.Contains(r.stderr.String(), "warn:") {
		t.Errorf("unexpected warning: %s", r.stderr)
	}
}

func TestSubscriptionProfileWithoutLoginStopsTheLaunch(t *testing.T) {
	r := newSubRig(t, "[profiles.default]\nharness = \"fake\"\ncredential = \"subscription\"\n", time.Time{})
	r.l.HostEnv["FAKE_API_KEY"] = testKey
	_, err := r.launchEnv(t, nil)
	if err == nil || !strings.Contains(err.Error(), `run "ai-box login fake"`) {
		t.Fatalf("err = %v", err)
	}
	if len(r.fake.CallsTo("Run")) != 0 {
		t.Error("a container started")
	}
}

func TestAPIKeyProfileWithoutKeyStopsTheLaunch(t *testing.T) {
	r := newSubRig(t, "[profiles.default]\nharness = \"fake\"\ncredential = \"api-key\"\n", subNow)
	_, err := r.launchEnv(t, nil)
	if err == nil || !strings.Contains(err.Error(), "set FAKE_API_KEY") {
		t.Fatalf("err = %v", err)
	}
}

func TestCredentialNoneGivesNoProxyAndNoCredential(t *testing.T) {
	r := newSubRig(t, "[profiles.default]\nharness = \"fake\"\ncredential = \"none\"\n", subNow)
	r.l.HostEnv["FAKE_API_KEY"] = testKey
	spec, err := r.launchEnv(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := envOf(spec)
	for _, k := range []string{"FAKE_BASE_URL", "FAKE_OAUTH_TOKEN", "FAKE_API_KEY"} {
		if _, ok := env[k]; ok {
			t.Errorf("%s is set", k)
		}
	}
	if strings.Contains(r.stderr.String(), "credential:") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestUnknownCredentialKindIsAnError(t *testing.T) {
	r := newSubRig(t, "[profiles.default]\nharness = \"fake\"\ncredential = \"magic\"\n", subNow)
	_, err := r.launchEnv(t, nil)
	if err == nil || !strings.Contains(err.Error(), `no credential "magic"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestExpiredTokenStopsAnExplicitProfileAndAutoFallsThrough(t *testing.T) {
	old := subNow.Add(-FakeLifetimeForTest - time.Hour)
	r := newSubRig(t, "[profiles.default]\nharness = \"fake\"\ncredential = \"subscription\"\n", old)
	if _, err := r.launchEnv(t, nil); err == nil || !strings.Contains(err.Error(), "ended on") {
		t.Fatalf("err = %v", err)
	}
	r = newSubRig(t, "", old)
	r.l.HostEnv["FAKE_API_KEY"] = testKey
	spec, err := r.launchEnv(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if envOf(spec)["FAKE_API_KEY"] == "" {
		t.Error("auto did not fall through to the API key")
	}
	if !strings.Contains(r.stderr.String(), "warn: the fake subscription can't be used: its token ended on") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestWarnsFromThirtyDaysBeforeTheEnd(t *testing.T) {
	r := newSubRig(t, "", subNow.Add(-FakeLifetimeForTest+12*24*time.Hour))
	if _, err := r.launchEnv(t, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.stderr.String(), `warn: the fake subscription token ends in 12 days; run "ai-box login fake"`) {
		t.Errorf("stderr = %s", r.stderr)
	}
	r = newSubRig(t, "", subNow.Add(-FakeLifetimeForTest+40*24*time.Hour))
	if _, err := r.launchEnv(t, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.stderr.String(), "warn:") {
		t.Errorf("early warning: %s", r.stderr)
	}
}

func TestNoCredentialAtAllWarns(t *testing.T) {
	r := newSubRig(t, "", time.Time{})
	if _, err := r.launchEnv(t, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.stderr.String(), "warn: no fake credential found (tried the fake subscription and the fake API key)") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestANewLoginReachesARunningProxy(t *testing.T) {
	old := storedKeyTTL
	storedKeyTTL = 0
	defer func() { storedKeyTTL = old }()
	r := newSubRig(t, "", subNow)
	_, err := r.launchEnv(t, func(env map[string]string) {
		bearerPing(t, env)
		r.put(t, "sub-SECONDTOKEN-0123456789abcdef", subNow)
		bearerPing(t, env)
	})
	if err != nil {
		t.Fatal(err)
	}
	if a, b := <-r.got, <-r.got; a[1] != "Bearer "+subToken || b[1] != "Bearer sub-SECONDTOKEN-0123456789abcdef" {
		t.Errorf("upstream credentials = %v %v", a, b)
	}
}

func TestRefusedTokenIsReportedAfterTheRun(t *testing.T) {
	r := newSubRig(t, "", subNow)
	r.code = 401
	_, err := r.launchEnv(t, func(env map[string]string) {
		bearerPing(t, env)
		if strings.Contains(r.stderr.String(), "refused") {
			t.Error("the message was printed during the run")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(r.stderr.String(), `warn: the provider refused the fake subscription token; run "ai-box login fake"`) != 1 {
		t.Errorf("stderr = %s", r.stderr)
	}
}
