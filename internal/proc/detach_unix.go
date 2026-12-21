//go:build !windows

package proc

import (
	"errors"
	"os/exec"
	"syscall"
)

// StartDetachedPID starts cmd in its own session and reaps the child
// asynchronously so long-running parents (such as `deja mcp`) do not leave
// zombies behind.
func StartDetachedPID(cmd *exec.Cmd) (int, error) {
	if cmd == nil {
		return 0, errors.New("proc: nil *exec.Cmd")
	}
	raw := detachCmd(cmd)
	if raw.SysProcAttr == nil {
		raw.SysProcAttr = &syscall.SysProcAttr{}
	}
	raw.SysProcAttr.Setsid = true
	if err := raw.Start(); err != nil {
		return 0, err
	}
	cmd.Process = raw.Process
	pid := raw.Process.Pid
	go func() {
		_ = raw.Wait()
	}()
	return pid, nil
}
