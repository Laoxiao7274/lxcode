//go:build windows

package codeintel

import (
	"os/exec"
	"syscall"
)

func hideProcWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
