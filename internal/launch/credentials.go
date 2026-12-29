package launch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/credproxy"
	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// TokenFile is the file in a box's folder that holds its proxy token.
const TokenFile = "proxy-token"

// credState is the proxy of one credential in one launch.
type credState struct {
	cred  harness.Credential
	proxy *credproxy.Proxy
	token string
}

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

// maskKey shows the start and the end of a key, so that a person can
// recognise it.
func maskKey(k string) string {
	if len(k) < 16 {
		return "…" + k[len(k)-min(len(k), 2):]
	}
	return k[:7] + "…" + k[len(k)-4:]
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

// startCredentials makes sure that every credential of the harness that has
// a key is served by a proxy, and gives running proxies the current key. It
// runs before every container start, because an F1 restart can change the
// profile and with it the key.
func (l *Launcher) startCredentials(ctx context.Context, ln *launch) error {
	ln.host = l.proxyHost()
	if ln.creds == nil {
		ln.creds = map[string]*credState{}
		ln.noKeyWarned = map[string]bool{}
	}
	for _, cred := range ln.adapter.Credentials() {
		key, source := l.credentialKey(ln.prof, ln.secrets, cred.Name)
		if key == "" {
			if !ln.noKeyWarned[cred.Name] {
				ln.noKeyWarned[cred.Name] = true
				l.warnf("no %s found in the host environment or the profile; the harness will ask for a login", cred.Name)
			}
			continue
		}
		if st := ln.creds[cred.Name]; st != nil {
			st.proxy.SetKey(key)
			continue
		}
		if cred.Route.Mode != harness.RouteBaseURL {
			// TODO: intercept mode (docs/design.md section 4.5) plugs in here:
			// create the per-box CA, listen for the provider's hostname,
			// and add --add-host and the trust-store settings to the spec.
			return fmt.Errorf("the %s harness needs the intercept mode for %s, which is not implemented", ln.adapter.Name(), cred.Name)
		}
		token, err := l.boxToken(ln)
		if err != nil {
			return fmt.Errorf("storing the proxy token: %w", err)
		}
		upstream := cred.Upstream
		if cred.UpstreamEnv != "" && l.HostEnv[cred.UpstreamEnv] != "" {
			upstream = l.HostEnv[cred.UpstreamEnv]
		}
		p, err := credproxy.Start(credproxy.Config{
			Upstream: upstream, Header: cred.Header, Key: key, Token: token, Listen: l.ProxyListen,
		})
		if err != nil {
			return fmt.Errorf("starting the credential proxy: %w", err)
		}
		ln.creds[cred.Name] = &credState{cred: cred, proxy: p, token: token}
		l.infof("credential: %s from %s (%s), via proxy", cred.Name, source, maskKey(key))
	}
	return nil
}

// proxyHost is how containers reach the host.
func (l *Launcher) proxyHost() string {
	if l.ProxyHost != "" {
		return l.ProxyHost
	}
	return "host.docker.internal"
}

// boxKeys are the placeholders that the box sees, by credential name.
func (ln *launch) boxKeys() map[string]string {
	out := map[string]string{}
	for name, st := range ln.creds {
		out[name] = st.token
	}
	return out
}

// credentialEnv is the environment that points the harness at the proxies:
// the token in place of the key, and the proxy's address.
func (ln *launch) credentialEnv() map[string]string {
	out := map[string]string{}
	for _, st := range ln.creds {
		r := st.cred.Route
		out[r.KeyEnv] = st.token
		out[r.BaseURLEnv] = ln.proxyURL(st)
	}
	return out
}

func (ln *launch) proxyURL(st *credState) string {
	return fmt.Sprintf("http://%s:%d", ln.host, st.proxy.Port())
}

func (ln *launch) closeCredentials() {
	for _, st := range ln.creds {
		st.proxy.Close()
	}
}
