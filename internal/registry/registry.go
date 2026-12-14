// Package registry owns the one thing that must be stable for an installed
// PWA: the TCP origin. It binds the listener before an app is started and
// keeps it for the lifetime of the registration.
package registry

import (
	"context"
	"fmt"
	"net"
	"strconv"

	"github.com/TheFranconianCoder/portier/internal/config"
)

// Allocate binds host:port and returns the listener and its origin. A port of
// zero walks the configured range until one is free. The caller keeps the
// listener; closing it is what releases the origin.
func Allocate(cfg config.Config, host string, port int) (net.Listener, string, error) {
	if host == "" {
		host = cfg.DefaultIP
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return nil, "", fmt.Errorf("host %q is not a concrete address", host)
		}
		if !ip.IsLoopback() && !cfg.AllowNonLoopback {
			return nil, "", fmt.Errorf("host %q is not loopback", host)
		}
	} else if !cfg.AllowNonLoopback {
		return nil, "", fmt.Errorf("host %q is not a loopback IP", host)
	}
	if port < 0 || port > 65535 {
		return nil, "", fmt.Errorf("port %d is invalid", port)
	}
	if port != 0 {
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
		if err != nil {
			return nil, "", fmt.Errorf("bind %s: %w", addr, err)
		}
		return ln, addr, nil
	}
	for p := cfg.PortMin; p <= cfg.PortMax; p++ {
		addr := net.JoinHostPort(host, strconv.Itoa(p))
		ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
		if err != nil {
			continue
		}
		return ln, addr, nil
	}
	return nil, "", fmt.Errorf("no free port in %d-%d on %s", cfg.PortMin, cfg.PortMax, host)
}
