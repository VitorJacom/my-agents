//go:build windows

package gate

import (
	"context"
	"os/exec"
	"time"
)

func newTestCommand(ctx context.Context, cmdStr string) *exec.Cmd {
	c := exec.CommandContext(ctx, "cmd", "/C", cmdStr)
	c.WaitDelay = 200 * time.Millisecond
	return c
}
