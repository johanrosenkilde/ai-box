package login

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/cred"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	_ "github.com/johanrosenkilde/ai-box/internal/harness/fake"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/paths"
)

const token = "tok-SECRETVALUE-0123456789abcdef"

var ref = cred.Ref{Harness: "fake", Kind: "subscription", Login: "default"}
var now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

type scripted struct {
	answer string
	err    error
	asked  []string
}

func (s *scripted) ReadSecret(prompt string) (string, error) {
	s.asked = append(s.asked, prompt)
	return s.answer, s.err
}

type rig struct {
	l              *Login
	fake           *docker.Fake
	store          cred.FileStore
	prompt         *scripted
	stdout, stderr *bytes.Buffer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	p := paths.Paths{Data: filepath.Join(root, "data"), Config: filepath.Join(root, "config"), Cache: filepath.Join(root, "cache")}
	cfg, err := config.Parse(nil, p.Config)
	if err != nil {
		t.Fatal(err)
	}
	fake := &docker.Fake{Images: map[string]bool{}}
	r := &rig{fake: fake, store: cred.FileStore{Dir: filepath.Join(root, "creds")}, prompt: &scripted{answer: token + "\n"},
		stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	r.l = &Login{
		Docker: fake, Images: &image.Builder{Runner: fake, Paths: p}, Config: cfg, Store: r.store, Prompter: r.prompt,
		Stdin: strings.NewReader(""), Stdout: r.stdout, Stderr: r.stderr, TTY: true, UID: 501, GID: 20,
		Now: func() time.Time { return now },
	}
	return r
}

func adapter(t *testing.T) harness.Adapter {
	t.Helper()
	a, err := harness.Get("fake")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestLoginRunsThrowawayContainerAndStoresThePastedToken(t *testing.T) {
	r := newRig(t)
	var spec docker.RunSpec
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) { spec = s; return 0, nil }
	if err := r.l.Login(context.Background(), adapter(t), "", ""); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(spec.Args, " ")
	for _, want := range []string{"run --rm -it --name ai-box-login-", "fake-login"} {
		if !strings.Contains(args, want) {
			t.Errorf("args %q lack %q", args, want)
		}
	}
	for _, bad := range []string{"--mount", "-v ", "--volume", "--privileged", "--network host"} {
		if strings.Contains(args, bad) {
			t.Errorf("the login container has %q: %s", bad, args)
		}
	}
	got, ok, err := r.store.Get(ref)
	if err != nil || !ok || got.Value != token || !got.Created.Equal(now) {
		t.Fatalf("stored %+v ok=%v err=%v", got, ok, err)
	}
	if len(r.prompt.asked) != 1 {
		t.Errorf("prompts = %v", r.prompt.asked)
	}
	for _, out := range []string{r.stdout.String(), r.stderr.String(), args, strings.Join(spec.Env, " ")} {
		if strings.Contains(out, token) {
			t.Errorf("the token is in the output: %s", out)
		}
	}
	if !strings.Contains(r.stderr.String(), "stored the fake subscription token tok-SEC…cdef") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestLoginDoesNotReadTheContainersOutput(t *testing.T) {
	r := newRig(t)
	r.prompt.answer = "tok-FROMTHEPROMPT-0123456789abcdef"
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		io.Out.Write([]byte("Your token: tok-FROMTHECONTAINER-0123456789abcdef\n"))
		return 0, nil
	}
	if err := r.l.Login(context.Background(), adapter(t), "", ""); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := r.store.Get(ref); got.Value != "tok-FROMTHEPROMPT-0123456789abcdef" {
		t.Errorf("stored %q", got.Value)
	}
}

func TestLoginRefusesABadTokenAndStoresNothing(t *testing.T) {
	r := newRig(t)
	for _, bad := range []string{"", "short", "contains space and is long enough to pass the length check"} {
		r.prompt.answer = bad
		err := r.l.Login(context.Background(), adapter(t), "", "")
		if err == nil {
			t.Errorf("%q was accepted", bad)
		} else if len(bad) > 10 && strings.Contains(err.Error(), bad) {
			t.Errorf("the error shows the token: %v", err)
		}
	}
	if _, ok, _ := r.store.Get(ref); ok {
		t.Error("a bad token was stored")
	}
}

func TestLoginStopsWhenTheContainerFails(t *testing.T) {
	r := newRig(t)
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) { return 3, nil }
	err := r.l.Login(context.Background(), adapter(t), "", "")
	if err == nil || !strings.Contains(err.Error(), "code 3") {
		t.Fatalf("err = %v", err)
	}
	if len(r.prompt.asked) != 0 {
		t.Error("asked for a token after a failed login")
	}
}

func TestLoginNeedsATerminalAndAPrompter(t *testing.T) {
	r := newRig(t)
	r.l.TTY = false
	if err := r.l.Login(context.Background(), adapter(t), "", ""); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Errorf("err = %v", err)
	}
	if len(r.fake.CallsTo("Run")) != 0 {
		t.Error("a container started")
	}
}

func TestLoginReplacesAnExistingToken(t *testing.T) {
	r := newRig(t)
	r.store.Put(ref, cred.Secret{Value: "tok-OLD-0123456789abcdef", Created: now.Add(-time.Hour)})
	if err := r.l.Login(context.Background(), adapter(t), "", ""); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := r.store.Get(ref); got.Value != token {
		t.Errorf("stored %q", got.Value)
	}
	if !strings.Contains(r.stderr.String(), "replaced") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestStatus(t *testing.T) {
	r := newRig(t)
	ok, err := r.l.Status(adapter(t), "", "")
	if err != nil || ok || !strings.Contains(r.stdout.String(), `not logged in; run "ai-box login fake"`) {
		t.Fatalf("ok=%v err=%v out=%s", ok, err, r.stdout)
	}
	r.stdout.Reset()
	r.store.Put(ref, cred.Secret{Value: token, Created: now.Add(-10 * 24 * time.Hour)})
	ok, err = r.l.Status(adapter(t), "", "")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	out := r.stdout.String()
	for _, want := range []string{"logged in", "created 2026-12-19", "ends about 2027-03-29, in 90 days", "tok-SEC…cdef"} {
		if !strings.Contains(out, want) {
			t.Errorf("status %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, token) {
		t.Error("status shows the token")
	}
	r.stdout.Reset()
	r.store.Put(ref, cred.Secret{Value: token, Created: now.Add(-200 * 24 * time.Hour)})
	r.l.Status(adapter(t), "", "")
	if !strings.Contains(r.stdout.String(), "ended 2027-") && !strings.Contains(r.stdout.String(), "ended 2026-") {
		t.Errorf("status = %s", r.stdout)
	}
}

func TestLogout(t *testing.T) {
	r := newRig(t)
	if err := r.l.Logout(adapter(t), "", ""); err != nil || !strings.Contains(r.stdout.String(), "not logged in") {
		t.Fatalf("err=%v out=%s", err, r.stdout)
	}
	r.store.Put(ref, cred.Secret{Value: token, Created: now})
	if err := r.l.Logout(adapter(t), "", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := r.store.Get(ref); ok {
		t.Error("still stored")
	}
	if strings.Contains(r.stdout.String(), token) || !strings.Contains(r.stdout.String(), "stays valid") {
		t.Errorf("out = %s", r.stdout)
	}
}

func TestUnknownKindAndHarnessWithoutLogin(t *testing.T) {
	r := newRig(t)
	if err := r.l.Login(context.Background(), adapter(t), "api-key", ""); err == nil {
		t.Error("api-key has no login but was accepted")
	}
	if err := r.l.Logout(adapter(t), "bogus", ""); err == nil {
		t.Error("bogus kind accepted")
	}
}
