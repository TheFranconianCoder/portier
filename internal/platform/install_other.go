//go:build !linux && !darwin && !windows

package platform

import "fmt"

// Install is unsupported on this platform.
func Install(_, _ string) error { return fmt.Errorf("portier: unsupported platform") }

// Uninstall is unsupported on this platform.
func Uninstall() error { return fmt.Errorf("portier: unsupported platform") }

// Restart is unsupported on this platform.
func Restart() error { return fmt.Errorf("portier: unsupported platform") }

// Installed is unsupported on this platform.
func Installed() (bool, string) { return false, "" }
