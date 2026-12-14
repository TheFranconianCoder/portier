package registry

import (
	"net"
	"testing"

	"github.com/TheFranconianCoder/portier/internal/config"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func TestAllocateFromRange(t *testing.T) {
	base := freePort(t)
	cfg := config.Default()
	cfg.DefaultIP = "127.0.0.1"
	cfg.PortMin = base
	cfg.PortMax = base + 10

	ln1, origin1, err := Allocate(cfg, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln1.Close() }()
	ln2, origin2, err := Allocate(cfg, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln2.Close() }()
	if origin1 == origin2 {
		t.Fatalf("both allocations got %s", origin1)
	}
}

func TestAllocateFixedPortConflicts(t *testing.T) {
	port := freePort(t)
	cfg := config.Default()
	cfg.DefaultIP = "127.0.0.1"
	ln, origin, err := Allocate(cfg, "127.0.0.1", port)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if _, _, err := Allocate(cfg, "127.0.0.1", port); err == nil {
		t.Fatalf("second bind on %s succeeded", origin)
	}
}

func TestAllocateRejectsNonLoopback(t *testing.T) {
	cfg := config.Default()
	if _, _, err := Allocate(cfg, "192.0.2.10", 0); err == nil {
		t.Fatal("want an error")
	}
	cfg.AllowNonLoopback = true
	ln, _, err := Allocate(cfg, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
}
