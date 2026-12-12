//go:build !windows

package diagram

import (
	"os/exec"
	"syscall"
)

// detach starts the viewer in its own session so it is not tied to
// Switchboard's terminal or process group.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
