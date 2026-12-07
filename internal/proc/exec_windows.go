//go:build windows

package proc

import (
	"context"
	"errors"
	"os"
)

// ExecInteractive runs argv attached to os.Stdin, os.Stdout, and os.Stderr and
// waits for it to exit, because Windows has no in-place execve replacement.
func ExecInteractive(dir string, argv []string) error {
	if len(argv) == 0 || argv[0] == "" {
		return errors.New("proc: empty command")
	}
	c := InteractiveCommandContext(context.Background(), argv[0], argv[1:]...)
	if dir != "" {
		c.Dir = dir
	}
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}
