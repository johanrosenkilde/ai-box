package launch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/cred"
	"github.com/johanrosenkilde/ai-box/internal/credproxy"
	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// TokenFile is the file in a box's folder that holds its proxy token.
const TokenFile = "proxy-token"

// credState is the proxy of the credential in one launch.
type credState struct {
	kind  harness.CredentialKind
	proxy *credproxy.Proxy
	token string
}

// selection is the credential that a launch uses.
type selection struct {
	kind   harness.CredentialKind
	value  string
	source string    // for example "the host environment"; empty for a stored value
	ref    cred.Ref  // for a stored value
	made   time.Time // when a stored value was created
}

// ends is when a stored value stops working, or the zero time.
func (s *selection) ends() time.Time {
	if s.kind.Lifetime == 0 || s.made.IsZero() {
		return time.Time{}
	}
	return s.made.Add(s.kind.Lifetime)
}

func (l *Launcher) now() time.Time {
	if l.Clock != nil {
		return l.Clock()
	}
	return time.Now()
}

// ExpiryWarning is how long before the end of a stored credential the
// launcher starts to warn.
const ExpiryWarning = 30 * 24 * time.Hour

// credentialKey finds the value of a credential. A profile entry of that name
// comes first, then the host environment of the calling shell. source says
// where the value came from, for the launch message.
func (l *Launcher) credentialKey(prof *config.Resolved, secrets map[string]string, name string) (key, source string) {
	if e, ok := prof.Env[name]; ok {
		switch {
		case e.Literal != nil && *e.Literal != "":
			return *e.Literal, "the profile"
		case e.Source != nil && secrets[name] != "":
			return secrets[name], e.Source.Describe()
		}
	}
	if v := l.HostEnv[name]; v != "" {
		return v, "the host environment"
	}
	return "", ""
}

// boxToken returns the box's proxy token, and makes one on first use. It is
// stored with the box, mode 0600, so that the harness sees the same key on
// every resume. The token only works through the proxy of the running
// launcher of that box.
func (l *Launcher) boxToken(ln *launch) (string, error) {
	file := filepath.Join(l.boxes(ln).Dir(ln.b.ID), TokenFile)
	data, err := os.ReadFile(file)
	if tok := strings.TrimSpace(string(data)); err == nil && strings.HasSuffix(tok, credproxy.TokenMarker) {
		return tok, nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	tok, err := credproxy.NewToken()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(file, []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	return tok, nil
}

// lookup finds the value of a credential kind. It returns a nil selection and
// a reason when the kind has no usable value.
func (l *Launcher) lookup(ln *launch, k harness.CredentialKind) (*selection, string, error) {
	if k.Stored {
		if l.Creds == nil {
			return nil, "there is no login", nil
		}
		ref := cred.Ref{Harness: ln.adapter.Name(), Kind: k.ID}.WithDefaults()
		s, ok, err := l.Creds.Get(ref)
		if err != nil {
			return nil, "", fmt.Errorf("reading the %s: %w", k.Label, err)
		}
		if !ok {
			return nil, "there is no login", nil
		}
		sel := &selection{kind: k, value: s.Value, ref: ref, made: s.Created}
		if end := sel.ends(); !end.IsZero() && !l.now().Before(end) {
			return nil, "its token ended on " + end.Format("2006-01-02"), nil
		}
		return sel, "", nil
	}
	if k.Env == "" {
		return nil, "it has no source", nil
	}
	if v, source := l.credentialKey(ln.prof, ln.secrets, k.Env); v != "" {
		return &selection{kind: k, value: v, source: source}, "", nil
	}
	return nil, "no " + k.Env + " in the host environment or the profile", nil
}

// howToGet says what the user does to get a credential of kind k.
func howToGet(ln *launch, k harness.CredentialKind) string {
	if k.Stored {
		return fmt.Sprintf(`run "ai-box login %s"`, ln.adapter.Name())
	}
	return "set " + k.Env + " in the host environment or the profile"
}

// selectCredential chooses the credential of the launch from the profile's
// credential key. It returns nil when the box gets no proxy.
func (l *Launcher) selectCredential(ln *launch) (*selection, error) {
	kinds := ln.adapter.CredentialKinds()
	mode := ln.prof.Credential
	switch mode {
	case "none":
		return nil, nil
	case "", "auto":
		var tried []string
		for _, k := range kinds {
			sel, why, err := l.lookup(ln, k)
			if err != nil {
				return nil, err
			}
			if sel != nil {
				return sel, nil
			}
			if k.Stored && why != "there is no login" {
				l.warnOnce(ln, fmt.Sprintf("the %s can't be used: %s; %s", k.Label, why, howToGet(ln, k)))
			}
			tried = append(tried, k.Label)
		}
		if len(kinds) > 0 {
			l.warnOnce(ln, fmt.Sprintf("no %s credential found (tried the %s); the harness will ask for a login inside the box",
				ln.adapter.Name(), strings.Join(tried, " and the ")))
		}
		return nil, nil
	}
	var ids []string
	for _, k := range kinds {
		ids = append(ids, k.ID)
		if k.ID != mode {
			continue
		}
		sel, why, err := l.lookup(ln, k)
		if err != nil {
			return nil, err
		}
		if sel == nil {
			return nil, fmt.Errorf("profile %q uses the %s, but %s; %s", ln.prof.Name, k.Label, why, howToGet(ln, k))
		}
		return sel, nil
	}
	return nil, fmt.Errorf("profile %q: the %s harness has no credential %q (use auto, none, or %s)",
		ln.prof.Name, ln.adapter.Name(), mode, strings.Join(ids, " or "))
}

func (l *Launcher) warnOnce(ln *launch, msg string) {
	if ln.credWarned == nil {
		ln.credWarned = map[string]bool{}
	}
	if !ln.credWarned[msg] {
		ln.credWarned[msg] = true
		l.warnf("%s", msg)
	}
}

// storedKeyTTL is how long a read of a stored credential stays valid.
var storedKeyTTL = 5 * time.Second

// storedKey reads a stored credential for the proxy. The value is cached for a
// few seconds, so that a new login reaches a running proxy without a read per
// request.
func (l *Launcher) storedKey(sel *selection) func() string {
	var mu sync.Mutex
	var last string
	var at time.Time
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		if !at.IsZero() && time.Since(at) < storedKeyTTL {
			return last
		}
		at = time.Now()
		if s, ok, err := l.Creds.Get(sel.ref); err == nil && ok {
			last = s.Value
		}
		return last
	}
}

// startCredentials chooses the credential, serves it through a proxy, and
// switches the proxy when a profile change picks another kind. It runs before
// every container start, because an F1 restart can change the profile and with
// it the credential.
func (l *Launcher) startCredentials(ctx context.Context, ln *launch) error {
	ln.host = l.proxyHost()
	sel, err := l.selectCredential(ln)
	if err != nil {
		return err
	}
	if sel == nil {
		ln.closeCredentials()
		return nil
	}
	if st := ln.cred; st != nil {
		if st.kind.ID == sel.kind.ID {
			st.proxy.SetKey(sel.value)
			return nil
		}
		ln.closeCredentials()
	}
	if sel.kind.Route.Mode != harness.RouteBaseURL {
		// TODO: intercept mode (docs/design.md section 4.5) plugs in here:
		// create the per-box CA, listen for the provider's hostname,
		// and add --add-host and the trust-store settings to the spec.
		return fmt.Errorf("the %s harness needs the intercept mode for the %s, which is not implemented", ln.adapter.Name(), sel.kind.Label)
	}
	token, err := l.boxToken(ln)
	if err != nil {
		return fmt.Errorf("storing the proxy token: %w", err)
	}
	upstream := sel.kind.Upstream
	if sel.kind.UpstreamEnv != "" && l.HostEnv[sel.kind.UpstreamEnv] != "" {
		upstream = l.HostEnv[sel.kind.UpstreamEnv]
	}
	cfg := credproxy.Config{
		Upstream: upstream, Header: sel.kind.Header, Key: sel.value, Token: token, Listen: l.ProxyListen,
	}
	if sel.kind.Stored {
		cfg.KeyFunc = l.storedKey(sel)
		cfg.OnUnauthorized = func() { ln.refused.Store(true) }
	}
	p, err := credproxy.Start(cfg)
	if err != nil {
		return fmt.Errorf("starting the credential proxy: %w", err)
	}
	ln.cred = &credState{kind: sel.kind, proxy: p, token: token}
	l.infof("credential: %s, via proxy", l.describe(sel))
	if end := sel.ends(); !end.IsZero() {
		if left := end.Sub(l.now()); left < ExpiryWarning {
			l.warnOnce(ln, fmt.Sprintf(`the %s token ends in %d days; run "ai-box login %s"`,
				sel.kind.Label, int((left+24*time.Hour-1)/(24*time.Hour)), ln.adapter.Name()))
		}
	}
	return nil
}

// describe is the credential part of the launch message.
func (l *Launcher) describe(sel *selection) string {
	if sel.kind.Stored {
		made := ""
		if !sel.made.IsZero() {
			made = ", created " + sel.made.Format("2006-01-02")
		}
		end := ""
		if e := sel.ends(); !e.IsZero() {
			end = ", ends " + e.Format("2006-01-02")
		}
		return fmt.Sprintf("%s (login %q%s%s)", sel.kind.Label, sel.ref.Login, made, end)
	}
	return fmt.Sprintf("%s from %s (%s)", sel.kind.Env, sel.source, cred.Mask(sel.value))
}

// reportRefusal tells the user that the provider refused a stored credential
// during the run. It prints once, after the box has ended, because messages
// during the run would land in the harness's terminal.
func (ln *launch) reportRefusal(l *Launcher) {
	if ln.cred != nil && ln.refused.Swap(false) {
		l.warnf(`the provider refused the %s token; run "ai-box login %s"`, ln.cred.kind.Label, ln.adapter.Name())
	}
}

// proxyHost is how containers reach the host.
func (l *Launcher) proxyHost() string {
	if l.ProxyHost != "" {
		return l.ProxyHost
	}
	return "host.docker.internal"
}

// boxCredential is the kind and the placeholder that the box gets. Both are
// empty when the box has no proxy.
func (ln *launch) boxCredential() (kind, token string) {
	if ln.cred == nil {
		return "", ""
	}
	return ln.cred.kind.ID, ln.cred.token
}

// credentialEnv is the environment that points the harness at the proxy: the
// token in place of the credential, and the proxy's address.
func (ln *launch) credentialEnv() map[string]string {
	out := map[string]string{}
	if st := ln.cred; st != nil {
		out[st.kind.Route.KeyEnv] = st.token
		out[st.kind.Route.BaseURLEnv] = ln.proxyURL(st)
	}
	return out
}

// credentialUnset lists the variables that the box doesn't get.
func (ln *launch) credentialUnset() []string {
	if ln.cred == nil {
		return nil
	}
	return ln.cred.kind.Unset
}

func (ln *launch) proxyURL(st *credState) string {
	return fmt.Sprintf("http://%s:%d", ln.host, st.proxy.Port())
}

func (ln *launch) closeCredentials() {
	if ln.cred != nil {
		ln.cred.proxy.Close()
		ln.cred = nil
	}
}
