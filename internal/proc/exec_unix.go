//go:build !windows

package proc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// execSyscall is a test seam around syscall.Exec so unit tests can verify path
// resolution, working-directory setup, and chdir rollback without replacing
// the test binary.
var execSyscall = syscall.Exec

// ExecInteractive replaces the current process with argv[0] via execve so a
// foreground terminal handoff keeps the caller's PID, process group, and
// controlling TTY instead of leaving a waiting parent in memory.
//
// When dir is non-empty, LookPath runs before changing directories (resolving
// relative paths against the original working directory), and the original
// working directory is restored if execve fails.
func ExecInteractive(dir string, argv []string) error {
	if len(argv) == 0 || argv[0] == "" {
		return errors.New("proc: empty command")
	}
	bin, err := LookPath(argv[0])
	if err != nil {
		return err
	}
	var prevDir string
	if dir != "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			prevDir = wd
			if !filepath.IsAbs(bin) {
				bin = filepath.Join(prevDir, bin)
			}
		}
		if chErr := os.Chdir(dir); chErr != nil {
			return chErr
		}
	}
	if execErr := execSyscall(bin, argv, os.Environ()); execErr != nil {
		if prevDir != "" {
			_ = os.Chdir(prevDir)
		}
		return fmt.Errorf("exec %s: %w", argv[0], execErr)
	}
	return nil
}
