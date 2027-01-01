//go:build windows

package airpipe

import (
	"os/exec"
	"syscall"
)

func hideBackgroundSubprocessWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
