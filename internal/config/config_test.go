package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg, used, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if used != path {
		t.Fatalf("path = %q, want %q", used, path)
	}
	if cfg.DefaultIP != "127.0.0.231" {
		t.Fatalf("default_ip = %q", cfg.DefaultIP)
	}
	if cfg.PortMin != 40000 || cfg.PortMax != 49999 {
		t.Fatalf("port range = %d-%d", cfg.PortMin, cfg.PortMax)
	}
	if cfg.StartTimeout.D() != 30*time.Second {
		t.Fatalf("start_timeout = %s", cfg.StartTimeout.D())
	}
}

func TestLoadParsesDurations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	blob := "default_ip: 127.0.0.1\nstart_timeout: 2s\nidle_timeout: 1m\n"
	if err := os.WriteFile(path, []byte(blob), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StartTimeout.D() != 2*time.Second || cfg.IdleTimeout.D() != time.Minute {
		t.Fatalf("durations = %s / %s", cfg.StartTimeout.D(), cfg.IdleTimeout.D())
	}
}

func TestLoadRejectsNonLoopbackWithoutOptIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("default_ip: 192.0.2.10\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(path); err == nil || !strings.Contains(err.Error(), "allow_non_loopback") {
		t.Fatalf("err = %v, want the opt-in hint", err)
	}
}

func TestLoadAcceptsNonLoopbackWithOptIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	blob := "default_ip: 192.0.2.10\nallow_non_loopback: true\n"
	if err := os.WriteFile(path, []byte(blob), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(path); err != nil {
		t.Fatal(err)
	}
}

func TestWriteDefaultKeepsExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("default_ip: 127.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteDefault(path); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(blob) != "default_ip: 127.0.0.1\n" {
		t.Fatalf("existing file was rewritten: %q", blob)
	}
}
