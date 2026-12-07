package http

import (
	"crypto/tls"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/client"
)

// A hung upstream used to hold the request forever: the client returned
// http.DefaultClient, which has Timeout == 0.
func TestClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte("late"))
	}))
	t.Cleanup(srv.Close)

	clt := New(&client.Options{ID: uuid.New(), Name: "http-timeout-test"}, &Config{
		Timeout: 30 * time.Millisecond,
	})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, http.NoBody)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}

	start := time.Now()
	resp, err := clt.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("Do returned nil error, want a timeout")
	}

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took %v, want a bounded failure", elapsed)
	}

	if clt.client == http.DefaultClient {
		t.Fatal("client must not use http.DefaultClient")
	}

	if clt.client.Transport == http.DefaultTransport {
		t.Fatal("client must own its transport")
	}
}

func TestClientTLSWithCustomCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: srv.Certificate().Raw,
	})

	clt := New(&client.Options{ID: uuid.New(), Name: "http-tls-test"}, &Config{
		TLSCAPEM: string(certPEM),
	})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, http.NoBody)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}

	resp, err := clt.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	_ = resp.Body.Close()

	// The server certificate is not in the system pool; success proves the
	// configured CA was actually used.
}

func TestClientTLSRejectsUnknownCA(t *testing.T) {
	serverCert := selfSignedCert(t, "server.test")
	wrongCert := selfSignedCert(t, "server.test")

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{serverCert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: wrongCert.Certificate[0],
	})

	clt := New(&client.Options{ID: uuid.New(), Name: "http-tls-wrong-ca"}, &Config{
		TLSCAPEM:      string(certPEM),
		TLSServerName: "server.test",
	})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, http.NoBody)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}

	resp, err := clt.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("Do accepted a certificate signed by the wrong CA")
	}
}
