package udp

import (
	"bytes"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/client"
)

// startUDPEcho serves one loopback datagram echo and returns the listener
// address. Everything it opens is closed during cleanup.
func startUDPEcho(t *testing.T) string {
	t.Helper()

	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	done := make(chan struct{})

	go func() {
		defer close(done)

		// Bound the echo: a test that fails before writing must not hold the
		// cleanup forever.
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

		buf := make([]byte, 256)

		n, from, readErr := conn.ReadFromUDP(buf)
		if readErr != nil {
			return
		}

		_, _ = conn.WriteToUDP(buf[:n], from)
	}()

	t.Cleanup(func() {
		_ = conn.Close()
		<-done
	})

	return conn.LocalAddr().String()
}

func TestConnExposesRawConnection(t *testing.T) {
	addr := startUDPEcho(t)

	clt, err := New(&client.Options{ID: uuid.New(), Name: "udp-conn-test"}, &Config{Addr: addr})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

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

	payload := []byte("raw-datagram-through-conn")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write through Conn: %v", err)
	}

	echo := make([]byte, 256)

	n, err := conn.Read(echo)
	if err != nil {
		t.Fatalf("read echo through Conn: %v", err)
	}

	if !bytes.Equal(echo[:n], payload) {
		t.Fatalf("echo = %q, want %q", echo[:n], payload)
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
