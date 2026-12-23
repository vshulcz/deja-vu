//go:build windows

package proc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The two parts of a .cmd shim that npm writes, with one space for each run of
// white space. The path of the target and %* come after them.
const (
	npmShimHead = `@ECHO off GOTO start :find_dp0 SET dp0=%~dp0 EXIT /b :start SETLOCAL CALL :find_dp0 `
	npmShimNode = `IF EXIST "%dp0%\node.exe" ( SET "_prog=%dp0%\node.exe" ) ELSE ( SET "_prog=node" SET PATHEXT=%PATHEXT:;.JS;=;% ) ` +
		`endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & "%_prog%" `
)

// ExecInteractive runs argv attached to os.Stdin, os.Stdout, and os.Stderr and
// waits for it to exit, because Windows has no in-place execve replacement.
func ExecInteractive(dir string, argv []string) error {
	if len(argv) == 0 || argv[0] == "" {
		return errors.New("proc: empty command")
	}
	argv = npmShimArgv(argv)
	c := InteractiveCommandContext(context.Background(), argv[0], argv[1:]...)
	if dir != "" {
		c.Dir = dir
	}
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

// npmShimArgv returns the command that an npm .cmd shim runs. cmd.exe ends a
// command at the first newline of an argument and expands %VAR% in it, so a
// prompt cannot go through the shim. Any other command is returned unchanged.
func npmShimArgv(argv []string) []string {
	shim, err := exec.LookPath(argv[0])
	if err != nil || !strings.EqualFold(filepath.Ext(shim), ".cmd") {
		return argv
	}
	data, err := os.ReadFile(shim)
	if err != nil {
		return argv
	}
	line, isShim := strings.CutPrefix(strings.Join(strings.Fields(string(data)), " "), npmShimHead)
	line, isNode := strings.CutPrefix(line, npmShimNode)
	line, hasTarget := strings.CutPrefix(line, `"%dp0%\`)
	target, hasArgs := strings.CutSuffix(line, `" %*`)
	if !isShim || !hasTarget || !hasArgs || strings.ContainsAny(target, `"%`) {
		return argv
	}
	// Take the path from the file itself: it can hold more than one space in a row.
	raw := string(data)
	target, _, _ = strings.Cut(raw[strings.LastIndex(raw, `"%dp0%\`)+len(`"%dp0%\`):], `"`)
	dir := filepath.Dir(shim)
	target = filepath.Join(dir, target)
	if !isNode {
		if !strings.EqualFold(filepath.Ext(target), ".exe") {
			return argv
		}
		return append([]string{target}, argv[1:]...)
	}
	node := filepath.Join(dir, "node.exe")
	if _, err := os.Stat(node); err != nil {
		if node, err = exec.LookPath("node.exe"); err != nil {
			return argv
		}
	}
	return append([]string{node, target}, argv[1:]...)
}
