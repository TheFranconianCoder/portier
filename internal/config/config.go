// Package config owns portier's defaults, its YAML file and the per-user paths
// it shares with the CLI and the service unit.
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration is a time.Duration that reads as "30s" in YAML.
type Duration time.Duration

// D returns the underlying duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var s string
	if err := value.Decode(&s); err != nil {
		return err
	}
	if strings.TrimSpace(s) == "" {
		*d = 0
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("duration %q: %w", s, err)
	}
	*d = Duration(v)
	return nil
}

// Config is the daemon configuration.
type Config struct {
	// DefaultIP is the loopback address new origins bind to. The whole
	// 127.0.0.0/8 range is loopback and a browser secure context, so the default
	// is deliberately not 127.0.0.1: portier must not collide with the services
	// that already live there.
	DefaultIP string `yaml:"default_ip"`
	PortMin   int    `yaml:"port_min"`
	PortMax   int    `yaml:"port_max"`

	LogLevel string `yaml:"log_level"`

	StartTimeout Duration `yaml:"start_timeout"`
	StopTimeout  Duration `yaml:"stop_timeout"`
	IdleTimeout  Duration `yaml:"idle_timeout"`

	// AllowNonLoopback is the explicit opt-in for a server install. Portier is
	// a desktop agent; binding it to a reachable address exposes every app it
	// proxies, so the user has to say so on purpose.
	AllowNonLoopback bool `yaml:"allow_non_loopback"`
}

// Default returns the desktop defaults.
func Default() Config {
	return Config{
		DefaultIP:    "127.0.0.231",
		PortMin:      40000,
		PortMax:      49999,
		LogLevel:     "info",
		StartTimeout: Duration(30 * time.Second),
		StopTimeout:  Duration(5 * time.Second),
		IdleTimeout:  Duration(5 * time.Minute),
	}
}

// Load reads the configuration. A missing file is not an error: the defaults
// are complete. The second return value is the path actually used.
func Load(path string) (Config, string, error) {
	if strings.TrimSpace(path) == "" {
		p, err := DefaultPath()
		if err != nil {
			return Config{}, "", err
		}
		path = p
	}
	cfg := Default()
	blob, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg.applyDefaults()
		return cfg, path, cfg.Validate()
	}
	if err != nil {
		return Config{}, path, err
	}
	if err := yaml.Unmarshal(blob, &cfg); err != nil {
		return Config{}, path, fmt.Errorf("parse %s: %w", path, err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return cfg, path, err
	}
	return cfg, path, nil
}

func (c *Config) applyDefaults() {
	d := Default()
	if strings.TrimSpace(c.DefaultIP) == "" {
		c.DefaultIP = d.DefaultIP
	}
	if c.PortMin == 0 {
		c.PortMin = d.PortMin
	}
	if c.PortMax == 0 {
		c.PortMax = d.PortMax
	}
	if strings.TrimSpace(c.LogLevel) == "" {
		c.LogLevel = d.LogLevel
	}
	if c.StartTimeout.D() == 0 {
		c.StartTimeout = d.StartTimeout
	}
	if c.StopTimeout.D() == 0 {
		c.StopTimeout = d.StopTimeout
	}
	if c.IdleTimeout.D() == 0 {
		c.IdleTimeout = d.IdleTimeout
	}
}

// Validate rejects values that would produce an unusable or exposed daemon.
func (c Config) Validate() error {
	ip := net.ParseIP(c.DefaultIP)
	if ip == nil {
		return fmt.Errorf("default_ip %q is not an IP address", c.DefaultIP)
	}
	if ip.IsUnspecified() {
		return fmt.Errorf("default_ip %q is not a concrete address", c.DefaultIP)
	}
	if !ip.IsLoopback() && !c.AllowNonLoopback {
		return fmt.Errorf("default_ip %q is not loopback: set allow_non_loopback true to accept that every proxied app becomes reachable", c.DefaultIP)
	}
	if c.PortMin < 1 || c.PortMax > 65535 || c.PortMin > c.PortMax {
		return fmt.Errorf("port range %d-%d is invalid", c.PortMin, c.PortMax)
	}
	switch strings.ToLower(strings.TrimSpace(c.LogLevel)) {
	case "debug", "info", "warn", "warning", "error":
	default:
		return fmt.Errorf("log_level %q is invalid", c.LogLevel)
	}
	if c.StartTimeout.D() <= 0 || c.StopTimeout.D() <= 0 {
		return errors.New("start_timeout and stop_timeout must be positive")
	}
	if c.IdleTimeout.D() < 0 {
		return errors.New("idle_timeout must not be negative")
	}
	return nil
}

// DefaultPath returns $XDG_CONFIG_HOME/portier/config.yaml (or the platform
// equivalent).
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "portier", "config.yaml"), nil
}

// AppsDir returns the directory that holds one manifest per registered app.
func AppsDir() (string, error) {
	p, err := DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "apps"), nil
}

// RuntimeDir returns the private runtime directory for sockets and ready files.
// It is stable across daemon and CLI invocations.
func RuntimeDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		return filepath.Join(dir, "portier"), nil
	}
	if runtime.GOOS == "windows" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(base, "portier", "run"), nil
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("portier-%d", os.Getuid())), nil
}

// StateDir returns where portier keeps logs and the origin registry.
func StateDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); dir != "" {
		return filepath.Join(dir, "portier"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Logs", "portier"), nil
	case "windows":
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(base, "portier"), nil
	default:
		return filepath.Join(home, ".local", "state", "portier"), nil
	}
}

// LogDir returns the per-app log directory.
func LogDir() (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "logs"), nil
}

// ControlSocket returns the CLI control socket path.
func ControlSocket() (string, error) {
	dir, err := RuntimeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "control.sock"), nil
}

// DaemonLog returns the daemon log file.
func DaemonLog() (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "daemon.log"), nil
}

// OriginsFile returns the JSON file that pins allocated origins.
func OriginsFile() (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "origins.json"), nil
}

// EnsureDirs creates every directory portier writes to, with owner-only modes.
func EnsureDirs() error {
	apps, err := AppsDir()
	if err != nil {
		return err
	}
	rt, err := RuntimeDir()
	if err != nil {
		return err
	}
	logs, err := LogDir()
	if err != nil {
		return err
	}
	for _, dir := range []string{filepath.Dir(apps), apps, rt, logs, filepath.Dir(logs)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

const defaultConfig = `# Portier configuration.
#
# Portier is a desktop agent: it owns one loopback origin per app and proxies
# to a Unix socket. 127.0.0.0/8 is loopback and a browser secure context, so the
# default address keeps the installed PWA working without TLS.
default_ip: 127.0.0.231
port_min: 40000
port_max: 49999
log_level: info
start_timeout: 30s
stop_timeout: 5s
idle_timeout: 5m

# Set this to true only when portier runs on a server you expose on purpose.
allow_non_loopback: false
`

// WriteDefault writes the commented default file if it does not exist.
func WriteDefault(path string) error {
	if strings.TrimSpace(path) == "" {
		p, err := DefaultPath()
		if err != nil {
			return err
		}
		path = p
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(defaultConfig), 0o600)
}
