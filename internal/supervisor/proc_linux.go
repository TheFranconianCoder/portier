//go:build linux

package supervisor

import (
	"os/exec"
	"syscall"
)

// configureProcess puts the child in its own process group and asks Linux to
// terminate it if portier dies. A daemon crash must not leave an app holding a
// socket the next daemon cannot replace.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGTERM,
	}
}
