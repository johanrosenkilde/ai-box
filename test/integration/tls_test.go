//go:build docker

package integration

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestDaemonRefusesClientsWithoutCertificate confirms that the test daemon
// answers neither plain HTTP nor a TLS handshake without a client certificate.
// Containers on the user's Docker can reach the daemon's port through the
// host's loopback, so the client certificate is the only protection.
func TestDaemonRefusesClientsWithoutCertificate(t *testing.T) {
	requireDocker(t)
	u, err := url.Parse(os.Getenv("AI_BOX_TEST_DOCKER_HOST"))
	if err != nil || u.Host == "" {
		t.Fatalf("AI_BOX_TEST_DOCKER_HOST = %q", os.Getenv("AI_BOX_TEST_DOCKER_HOST"))
	}
	client := &http.Client{Timeout: 10 * time.Second}

	resp, err := client.Get("http://" + u.Host + "/containers/json")
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("plain HTTP request was served: %s", resp.Status)
		}
	}

	ca, err := os.ReadFile(filepath.Join(os.Getenv("DOCKER_CERT_PATH"), "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}
	resp, err = client.Get("https://" + u.Host + "/containers/json")
	if err == nil {
		resp.Body.Close()
		t.Fatalf("TLS request without a client certificate was served: %s", resp.Status)
	}
}
