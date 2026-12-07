package udp

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/client"
)

func TestConfigEnsureDialTimeout(t *testing.T) {
	if got := (&Config{}).Ensure().DialTimeout; got != 0 {
		t.Fatalf("DialTimeout = %v, want 0 (OS default)", got)
	}

	if got := (&Config{DialTimeout: 5}).Ensure().DialTimeout; got != 5*time.Second {
		t.Fatalf("DialTimeout = %v, want 5s", got)
	}

	if got := (&Config{DialTimeout: -1}).Ensure().DialTimeout; got != 0 {
		t.Fatalf("negative DialTimeout = %v, want 0", got)
	}
}

func TestConnectAndDisconnect(t *testing.T) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	defer func() { _ = conn.Close() }()

	clt, err := New(&client.Options{ID: uuid.New(), Name: "udp-connect-test"}, &Config{Addr: conn.LocalAddr().String()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := clt.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	if err := clt.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
}
