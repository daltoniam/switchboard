//go:build windows

package diagram

import "os/exec"

func detach(*exec.Cmd) {}
