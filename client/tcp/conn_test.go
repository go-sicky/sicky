package tcp

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/client"
)

// startTCPEcho serves one loopback echo connection and returns the listener
// address. Everything it opens is closed during cleanup, so a test that fails
// before Disconnect cannot leave the echo goroutine parked on a read.
func startTCPEcho(t *testing.T) string {
	t.Helper()

	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	done := make(chan struct{})

	go func() {
		defer close(done)

		conn, acceptErr := ln.AcceptTCP()
		if acceptErr != nil {
			return
		}

		defer func() { _ = conn.Close() }()

		// Bound the echo: the client is expected to close, but a stuck peer
		// must not hold the test's cleanup forever.
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

		_, _ = io.Copy(conn, conn)
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})

	return ln.Addr().String()
}

func TestConnExposesRawConnection(t *testing.T) {
	addr := startTCPEcho(t)

	clt, err := New(&client.Options{ID: uuid.New(), Name: "tcp-conn-test"}, &Config{Addr: addr})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Close the client before the listener during cleanup, so the echo handler
	// sees EOF instead of reaching its deadline.
	t.Cleanup(func() { _ = clt.Disconnect() })

	if conn := clt.Conn(); conn != nil {
		t.Fatalf("Conn before Connect = %v, want nil", conn)
	}

	if err := clt.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	conn := clt.Conn()
	if conn == nil {
		t.Fatal("Conn after Connect = nil, want the live connection")
	}

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	payload := []byte("raw-bytes-through-conn")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write through Conn: %v", err)
	}

	echo := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, echo); err != nil {
		t.Fatalf("read echo through Conn: %v", err)
	}

	if !bytes.Equal(echo, payload) {
		t.Fatalf("echo = %q, want %q", echo, payload)
	}

	if err := clt.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}

	// A closed pointer must never be handed back: the caller would write into
	// a dead socket instead of noticing the connection is gone.
	if conn := clt.Conn(); conn != nil {
		t.Fatalf("Conn after Disconnect = %v, want nil", conn)
	}
}
