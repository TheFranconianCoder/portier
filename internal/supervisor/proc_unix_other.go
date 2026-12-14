//go:build !windows && !linux

package supervisor

import (
	"os/exec"
	"syscall"
)

// configureProcess puts the child in its own process group. macOS has no
// parent-death signal; a daemon crash can leave an app behind until the next
// launch replaces its socket.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
