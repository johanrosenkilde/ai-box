package credproxy

import (
	"bufio"
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	realKey = "REAL-KEY-VALUE-1234567890"
	token   = "ai-box-tok" + TokenMarker
)

func start(t *testing.T, header string, up http.Handler) (*Proxy, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(up)
	t.Cleanup(srv.Close)
	p, err := Start(Config{Upstream: srv.URL + "/base", Header: header, Key: realKey, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p, srv
}

func do(t *testing.T, p *Proxy, path string, h map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", "http://"+p.Addr()+path, strings.NewReader("body"))
	for k, v := range h {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestRejectsRequestsWithoutTheToken(t *testing.T) {
	called := false
	p, _ := start(t, "x-api-key", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	for _, h := range []map[string]string{
		nil,
		{"x-api-key": "wrong"},
		{"x-api-key": realKey},
		{"Authorization": "Bearer wrong"},
		{"Authorization": token}, // not a Bearer value
	} {
		resp, body := do(t, p, "/v1/messages", h)
		if resp.StatusCode != 401 {
			t.Errorf("headers %v: status %d", h, resp.StatusCode)
		}
		if strings.Contains(body, realKey) || strings.Contains(body, token) {
			t.Errorf("body leaks a secret: %s", body)
		}
	}
	if called {
		t.Error("an unauthorized request reached the upstream")
	}
}

func TestSwapsTheTokenForTheKey(t *testing.T) {
	var got http.Header
	var gotPath, gotBody string
	p, srv := start(t, "x-api-key", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, gotPath = r.Header.Clone(), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Write([]byte("ok"))
	}))
	for _, h := range []map[string]string{{"x-api-key": token}, {"Authorization": "Bearer " + token}} {
		resp, body := do(t, p, "/v1/messages", h)
		if resp.StatusCode != 200 || body != "ok" {
			t.Fatalf("%v: %d %q", h, resp.StatusCode, body)
		}
		if got.Get("x-api-key") != realKey || got.Get("Authorization") != "" {
			t.Errorf("upstream headers = %v", got)
		}
		if gotPath != "/base/v1/messages" || gotBody != "body" {
			t.Errorf("path %q body %q", gotPath, gotBody)
		}
		if got.Get("X-Forwarded-For") != "" {
			t.Error("forwarding headers were added")
		}
	}
	_ = srv
}

func TestAuthorizationBearerUpstream(t *testing.T) {
	var got http.Header
	p, _ := start(t, "Authorization", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header.Clone() }))
	do(t, p, "/x", map[string]string{"x-api-key": token})
	if got.Get("Authorization") != "Bearer "+realKey || got.Get("x-api-key") != "" {
		t.Errorf("upstream headers = %v", got)
	}
}

func TestSetKey(t *testing.T) {
	var got string
	p, _ := start(t, "x-api-key", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header.Get("x-api-key") }))
	p.SetKey("NEW")
	do(t, p, "/x", map[string]string{"x-api-key": token})
	if got != "NEW" {
		t.Errorf("key = %q", got)
	}
}

func TestStreamsResponsesIncrementally(t *testing.T) {
	release := make(chan struct{})
	p, _ := start(t, "x-api-key", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: one\n\n"))
		w.(http.Flusher).Flush()
		<-release
		w.Write([]byte("data: two\n\n"))
	}))
	req, _ := http.NewRequest("POST", "http://"+p.Addr()+"/s", nil)
	req.Header.Set("x-api-key", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	first := make(chan string, 1)
	go func() { l, _ := rd.ReadString('\n'); first <- l }()
	select {
	case l := <-first:
		if l != "data: one\n" {
			t.Errorf("first line = %q", l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first event did not arrive before the upstream finished")
	}
	close(release)
	rest, _ := io.ReadAll(rd)
	if !strings.Contains(string(rest), "data: two") {
		t.Errorf("rest = %q", rest)
	}
}

func TestSecretsNeverReachLogsOrErrors(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	// The upstream is closed, so forwarding fails.
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	p, err := Start(Config{Upstream: url, Key: realKey, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	resp, body := do(t, p, "/x", map[string]string{"x-api-key": token})
	if resp.StatusCode != 502 {
		t.Errorf("status %d", resp.StatusCode)
	}
	for _, s := range []string{body, logs.String()} {
		if strings.Contains(s, realKey) || strings.Contains(s, token) {
			t.Errorf("secret in %q", s)
		}
	}
	_, err = Start(Config{Upstream: "https://user:" + realKey + "@host", Key: "k", Token: "t"})
	if err == nil {
		// A userinfo URL is accepted, but must never be echoed.
		return
	}
	if strings.Contains(err.Error(), realKey) {
		t.Errorf("error leaks: %v", err)
	}
	if _, err := Start(Config{Upstream: "ftp://x:" + realKey + "@host", Key: "k", Token: "t"}); err == nil || strings.Contains(err.Error(), realKey) {
		t.Errorf("err = %v", err)
	}
}

func TestNewTokenIsUniqueAndMarked(t *testing.T) {
	a, _ := NewToken()
	b, _ := NewToken()
	if a == b || !strings.HasSuffix(a, TokenMarker) || !IsTokenSuffix(a[len(a)-20:]) {
		t.Errorf("tokens %q %q", a, b)
	}
}

func TestBearerUpstreamForwardsTheBetaHeaderUnchanged(t *testing.T) {
	var got http.Header
	p, _ := start(t, "Authorization", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header.Clone() }))
	do(t, p, "/v1/messages", map[string]string{
		"Authorization":  "Bearer " + token,
		"anthropic-beta": "claude-code-20250219,oauth-2025-04-20",
	})
	if got.Get("Authorization") != "Bearer "+realKey {
		t.Errorf("Authorization = %q", got.Get("Authorization"))
	}
	if got.Get("anthropic-beta") != "claude-code-20250219,oauth-2025-04-20" {
		t.Errorf("anthropic-beta = %q", got.Get("anthropic-beta"))
	}
}

func TestKeyFuncSuppliesTheKeyOfEachRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Header.Get("Authorization"))
	}))
	defer srv.Close()
	key := "ONE"
	p, err := Start(Config{Upstream: srv.URL, Header: "Authorization", KeyFunc: func() string { return key }, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	h := map[string]string{"Authorization": "Bearer " + token}
	if _, body := do(t, p, "/x", h); body != "Bearer ONE" {
		t.Errorf("body = %q", body)
	}
	key = "TWO"
	if _, body := do(t, p, "/x", h); body != "Bearer TWO" {
		t.Errorf("body = %q", body)
	}
	key = ""
	if _, body := do(t, p, "/x", h); body != "Bearer TWO" {
		t.Errorf("an empty result should keep the last key, got %q", body)
	}
}

func TestOnUnauthorizedFiresOnUpstream401Only(t *testing.T) {
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	n := 0
	p, err := Start(Config{Upstream: srv.URL, Key: realKey, Token: token, OnUnauthorized: func() { n++ }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	h := map[string]string{"x-api-key": token}
	do(t, p, "/x", h)
	do(t, p, "/x", map[string]string{"x-api-key": "wrong"}) // the proxy's own 401
	if n != 0 {
		t.Fatalf("fired %d times without an upstream 401", n)
	}
	status = 401
	do(t, p, "/x", h)
	if n != 1 {
		t.Errorf("fired %d times", n)
	}
}
