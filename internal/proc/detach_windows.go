//go:build windows

package proc

import (
	"errors"
	"os/exec"

	"github.com/vshulcz/deja-vu/internal/hideconsole"
)

// StartDetachedPID starts cmd with console suppression and releases the
// process handle while returning its PID.
func StartDetachedPID(cmd *exec.Cmd) (int, error) {
	if cmd == nil {
		return 0, errors.New("proc: nil *exec.Cmd")
	}
	raw := detachCmd(cmd)
	hideconsole.Apply(raw)
	if err := raw.Start(); err != nil {
		return 0, err
	}
	cmd.Process = raw.Process
	pid := raw.Process.Pid
	return pid, raw.Process.Release()
}
