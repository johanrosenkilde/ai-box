// Package credproxy is the reverse proxy that keeps a model provider's API
// key on the host. The box gets a token instead of the key. The proxy accepts
// only requests with the token, puts the key in their place and forwards them
// to the provider.
package credproxy

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
)

// TokenMarker ends every token. Claude Code remembers the last 20 characters
// of a key, so the marker lets the adapter recognise the entries that
// belong to ai-box tokens.
const TokenMarker = "-ai-box-token"

// NewToken returns a fresh random token.
func NewToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "ai-box-" + hex.EncodeToString(b) + TokenMarker, nil
}

// IsTokenSuffix reports whether s, the tail of a key, belongs to a token.
func IsTokenSuffix(s string) bool { return strings.HasSuffix(s, TokenMarker) }

// Config describes one proxy.
type Config struct {
	// Upstream is the base URL of the provider.
	Upstream string
	// Header is the header that carries the key: "x-api-key" or
	// "Authorization", which gets the value "Bearer <key>".
	Header string
	Key    string
	// KeyFunc, when set, supplies the key of each request in place of Key,
	// so the key can change while the proxy runs. An empty result falls
	// back to the last key that was set.
	KeyFunc func() string
	Token   string
	// OnUnauthorized is called when the provider answers 401 to a request
	// that the proxy forwarded, which means that it refused the key.
	OnUnauthorized func()
	// Listen is the address to listen on. The default is 127.0.0.1:0.
	Listen string
	// Transport sends the upstream requests. The default is the standard one.
	Transport http.RoundTripper
}

// Proxy is a running proxy.
type Proxy struct {
	ln       net.Listener
	srv      *http.Server
	upstream *url.URL
	header   string
	tokenSum [32]byte

	keyFunc func() string

	mu  sync.RWMutex
	key string
}

// Start begins serving. The caller closes the proxy when the launcher ends.
func Start(c Config) (*Proxy, error) {
	if c.Token == "" || (c.Key == "" && c.KeyFunc == nil) {
		return nil, errors.New("credproxy: token and key are required")
	}
	up, err := url.Parse(c.Upstream)
	if err != nil || up.Host == "" || (up.Scheme != "https" && up.Scheme != "http") {
		return nil, fmt.Errorf("credproxy: %q is not a valid upstream URL", redactURL(c.Upstream))
	}
	listen := c.Listen
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	p := &Proxy{ln: ln, upstream: up, header: c.Header, key: c.Key, keyFunc: c.KeyFunc, tokenSum: sha256.Sum256([]byte(c.Token))}
	if p.header == "" {
		p.header = "x-api-key"
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(p.upstream)
			r.Out.Host = p.upstream.Host
			r.Out.Header.Del("X-Api-Key")
			r.Out.Header.Del("Authorization")
			p.setKey(r.Out.Header)
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusUnauthorized && c.OnUnauthorized != nil {
				c.OnUnauthorized()
			}
			return nil
		},
		FlushInterval: -1,
		Transport:     c.Transport,
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeError(w, http.StatusBadGateway, "api_error", "ai-box proxy: the provider could not be reached")
		},
	}
	p.srv = &http.Server{Handler: p.guard(rp), ErrorLog: log.New(io.Discard, "", 0)}
	go p.srv.Serve(ln)
	return p, nil
}

func (p *Proxy) setKey(h http.Header) {
	p.mu.RLock()
	key := p.key
	p.mu.RUnlock()
	if p.keyFunc != nil {
		if k := p.keyFunc(); k != "" {
			key = k
			p.SetKey(k)
		}
	}
	if strings.EqualFold(p.header, "Authorization") {
		h.Set("Authorization", "Bearer "+key)
	} else {
		h.Set(p.header, key)
	}
}

// SetKey replaces the key, for example after a profile change.
func (p *Proxy) SetKey(key string) {
	p.mu.Lock()
	p.key = key
	p.mu.Unlock()
}

// Addr is the address that the proxy listens on.
func (p *Proxy) Addr() string { return p.ln.Addr().String() }

// Port is the port that the proxy listens on.
func (p *Proxy) Port() int { return p.ln.Addr().(*net.TCPAddr).Port }

// Close stops the proxy.
func (p *Proxy) Close() error { return p.srv.Close() }

// guard passes on only requests that present the token.
func (p *Proxy) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.authorized(r) {
			writeError(w, http.StatusUnauthorized, "authentication_error", "ai-box proxy: missing or wrong box token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (p *Proxy) authorized(r *http.Request) bool {
	cands := []string{r.Header.Get("X-Api-Key")}
	if auth := r.Header.Get("Authorization"); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		cands = append(cands, auth[7:])
	}
	ok := 0
	for _, c := range cands {
		sum := sha256.Sum256([]byte(c))
		ok |= subtle.ConstantTimeCompare(sum[:], p.tokenSum[:])
	}
	return ok == 1
}

func writeError(w http.ResponseWriter, status int, kind, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"type":"error","error":{"type":%q,"message":%q}}`, kind, msg)
}

// redactURL drops credentials that someone put into a URL.
func redactURL(s string) string {
	if u, err := url.Parse(s); err == nil && u.User != nil {
		u.User = nil
		return u.String()
	}
	return s
}
