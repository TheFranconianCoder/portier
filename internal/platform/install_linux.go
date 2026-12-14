//go:build linux

// Package platform installs portier as a per-user login agent. There is no
// tray and no window: the only visible artefact is the app's own PWA icon.
package platform

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/TheFranconianCoder/portier/internal/config"
)

const service = "portier.service"

// Install writes and enables the systemd user unit.
func Install(exe, configPath string) error {
	path, err := unitPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if configPath == "" {
		configPath, err = config.DefaultPath()
		if err != nil {
			return err
		}
	}
	configPath, err = filepath.Abs(configPath)
	if err != nil {
		return err
	}
	unit := fmt.Sprintf(`[Unit]
Description=Portier local app proxy
Documentation=https://github.com/TheFranconianCoder/portier
After=default.target

[Service]
Type=simple
ExecStart=%s serve --config %s
Restart=on-failure
RestartSec=1
RuntimeDirectory=portier
RuntimeDirectoryMode=0700
KillMode=mixed
TimeoutStopSec=10

[Install]
WantedBy=default.target
`, systemdQuote(exe), systemdQuote(configPath))
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		return err
	}
	if err := run("systemctl", "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("unit written to %s, but systemctl daemon-reload failed: %w", path, err)
	}
	if err := run("systemctl", "--user", "enable", "--now", service); err != nil {
		return fmt.Errorf("unit written to %s, but enabling failed: %w", path, err)
	}
	// enable --now is a no-op on an already active unit; restart applies a
	// changed ExecStart after an update.
	_ = run("systemctl", "--user", "restart", service)
	return nil
}

// Uninstall disables and removes the unit.
func Uninstall() error {
	path, err := unitPath()
	if err != nil {
		return err
	}
	_ = run("systemctl", "--user", "disable", "--now", service)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = run("systemctl", "--user", "daemon-reload")
	return nil
}

// Restart asks systemd to restart the unit.
func Restart() error {
	return run("systemctl", "--user", "restart", service)
}

// Installed reports whether the unit file exists.
func Installed() (bool, string) {
	path, err := unitPath()
	if err != nil {
		return false, ""
	}
	_, err = os.Stat(path)
	return err == nil, path
}

func unitPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "systemd", "user", service), nil
}

func run(name string, args ...string) error {
	out, err := exec.CommandContext(context.Background(), name, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

// systemdQuote keeps paths with spaces intact and escapes the specifier
// character systemd would otherwise interpret.
func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	if s != "" && !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + replacer.Replace(s) + `"`
}
