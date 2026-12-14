// Package openurl hands a plain URL to the operating system's default handler.
// Portier never tries to launch an installed PWA: the PWA is the entry point,
// not something the agent or a tool drives.
package openurl

import (
	"context"
	"os/exec"
	"runtime"
)

// Open starts the platform URL handler and does not wait for it.
func Open(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(context.Background(), "open", url)
	case "windows":
		cmd = exec.CommandContext(context.Background(), "rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.CommandContext(context.Background(), "xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
