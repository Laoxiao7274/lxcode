//go:build !windows

package codeintel

import "os/exec"

func hideProcWindow(_ *exec.Cmd) {}
