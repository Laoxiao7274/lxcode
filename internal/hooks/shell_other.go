//go:build !windows

package hooks

import (
	"context"
	"os/exec"
)

func buildShellCmd(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", command)
}
