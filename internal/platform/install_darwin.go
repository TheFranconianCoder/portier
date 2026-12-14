//go:build darwin

package platform

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/TheFranconianCoder/portier/internal/config"
)

const label = "dev.franconian.portier"

// Install writes and bootstraps a per-user LaunchAgent. A LaunchAgent has no
// Dock icon; KeepAlive restarts a crash but leaves a deliberate exit alone.
func Install(exe, configPath string) error {
	path, err := plistPath()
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
	logPath, err := config.DaemonLog()
	if err != nil {
		return err
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>serve</string>
		<string>--config</string>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
	<key>ProcessType</key><string>Background</string>
	<key>StandardOutPath</key><string>%s</string>
	<key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, xmlEscape(label), xmlEscape(exe), xmlEscape(configPath), xmlEscape(logPath), xmlEscape(logPath))
	if err := os.WriteFile(path, []byte(plist), 0o600); err != nil {
		return err
	}
	_ = run("launchctl", "bootout", guiDomain(), path)
	if err := run("launchctl", "bootstrap", guiDomain(), path); err != nil {
		return fmt.Errorf("plist written to %s, but bootstrap failed: %w", path, err)
	}
	_ = run("launchctl", "enable", guiDomain()+"/"+label)
	return nil
}

// Uninstall removes the LaunchAgent.
func Uninstall() error {
	path, err := plistPath()
	if err != nil {
		return err
	}
	_ = run("launchctl", "bootout", guiDomain(), path)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Restart kicks the agent.
func Restart() error {
	return run("launchctl", "kickstart", "-k", guiDomain()+"/"+label)
}

// Installed reports whether the plist exists.
func Installed() (bool, string) {
	path, err := plistPath()
	if err != nil {
		return false, ""
	}
	_, err = os.Stat(path)
	return err == nil, path
}

func plistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), nil
}

func guiDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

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

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}
