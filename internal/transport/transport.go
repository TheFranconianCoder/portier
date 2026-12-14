// Package transport probes whether this host can carry HTTP over a Unix
// domain socket. Portier decides the transport; an app only honours the
// --socket or --addr flag it is given.
package transport

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Capability is the probe result.
type Capability struct {
	Unix   bool
	Reason string
}

// Probe creates, dials and removes a temporary socket in dir.
func Probe(dir string) Capability {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Capability{Reason: err.Error()}
	}
	path := filepath.Join(dir, fmt.Sprintf("probe-%d.sock", time.Now().UnixNano()))
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", path)
	if err != nil {
		return Capability{Reason: err.Error()}
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(path)
	}()
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(context.Background(), "unix", path)
	if err != nil {
		return Capability{Reason: err.Error()}
	}
	_ = conn.Close()
	return Capability{Unix: true}
}
