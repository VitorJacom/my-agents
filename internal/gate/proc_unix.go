//go:build !windows

package gate

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

func newTestCommand(ctx context.Context, cmdStr string) *exec.Cmd {
	c := exec.CommandContext(ctx, "sh", "-c", cmdStr)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error {
		if c.Process != nil {
			return syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	c.WaitDelay = 200 * time.Millisecond
	return c
}
