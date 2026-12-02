package http

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/client"
)

func TestClientLifecycle(t *testing.T) {
	clt := New(&client.Options{ID: uuid.New(), Name: "http-test"}, &Config{})
	if clt == nil {
		t.Fatal("New must succeed")
	}

	if err := clt.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// Call has no target in its signature, so it cannot carry a request and
	// must report that rather than a false success.
	if err := clt.Call(); !errors.Is(err, client.ErrClientNotImplemented) {
		t.Fatalf("Call = %v, want ErrClientNotImplemented", err)
	}

	if err := clt.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
}

// TestDoWithTransportHonoursEachDialFunc: the dial-overriding transport used
// to be cached once per client and key on nothing, so every DialFunc after
// the first was ignored and the request silently went to the first backend.
func TestDoWithTransportHonoursEachDialFunc(t *testing.T) {
	newServer := func(body string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)

		return srv
	}

	first := newServer("first")
	second := newServer("second")

	dialTo := func(srv *httptest.Server) DialFunc {
		addr := strings.TrimPrefix(srv.URL, "http://")

		return func(string) (string, error) { return addr, nil }
	}

	clt := New(&client.Options{ID: uuid.New(), Name: "http-dial-test"}, &Config{})

	for _, tc := range []struct {
		srv  *httptest.Server
		want string
	}{
		{first, "first"},
		{second, "second"},
		{first, "first"},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://upstream.internal/x", http.NoBody)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}

		resp, err := clt.DoWithTransport(req, dialTo(tc.srv))
		if err != nil {
			t.Fatalf("DoWithTransport: %v", err)
		}

		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if string(body) != tc.want {
			t.Fatalf("body = %q, want %q: the request reached the wrong backend", body, tc.want)
		}

		if resp.Request.Host != "upstream.internal" {
			t.Fatalf("Host = %q, want the caller's host", resp.Request.Host)
		}
	}
}

// TestDialFuncKeepsTLSName: rewriting URL.Host to the dial target also
// rewrote the TLS name, so HTTPS through a DialFunc verified the
// certificate against the IP and a certificate for the real host could
// never validate.
func TestDialFuncKeepsTLSName(t *testing.T) {
	const serverName = "myapp.internal"

	cert := selfSignedCert(t, serverName)
	sni := make(chan string, 1)

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			select {
			case sni <- hello.ServerName:
			default:
			}

			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("tls listen: %v", err)
	}

	defer func() { _ = ln.Close() }()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}

		// The handshake is expected to fail verification; the server name is
		// recorded before that.
		_ = conn.(*tls.Conn).Handshake()
		_ = conn.Close()
	}()

	clt := New(&client.Options{ID: uuid.New(), Name: "http-tls-name-test"}, &Config{})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+serverName+"/x", http.NoBody)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}

	// The dial target is the local listener; the certificate is not trusted,
	// so Do is expected to fail. The SNI is what this test asserts.
	if resp, derr := clt.DoWithTransport(req, func(string) (string, error) { return ln.Addr().String(), nil }); derr == nil {
		_ = resp.Body.Close()
	}

	select {
	case got := <-sni:
		if got != serverName {
			t.Fatalf("SNI = %q, want %q", got, serverName)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no TLS handshake reached the server")
	}
}

// selfSignedCert builds a certificate for name so a TLS client would have
// something meaningful to verify against.
func selfSignedCert(t *testing.T, name string) tls.Certificate {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
