//go:build !windows

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/vshulcz/deja-vu/internal/proc"
)

func kimiAncestors(depth int) []kimiAncestor {
	if runtime.GOOS == "linux" {
		return kimiLinuxAncestors(depth)
	}
	return kimiPSAncestors(depth)
}

func kimiLinuxAncestors(depth int) []kimiAncestor {
	return kimiLinuxAncestorsFrom("/proc", os.Getppid(), depth)
}

func kimiLinuxAncestorsFrom(procRoot string, startPID, depth int) []kimiAncestor {
	var out []kimiAncestor
	pid := startPID
	seen := map[int]bool{}
	for i := 0; i < depth && pid > 1 && !seen[pid]; i++ {
		seen[pid] = true
		p := strconv.Itoa(pid)
		stat, err := os.ReadFile(filepath.Join(procRoot, p, "stat"))
		if err != nil {
			break
		}
		// pid (comm) state ppid ...; comm may hold spaces and parens.
		idx := bytes.LastIndexByte(stat, ')')
		if idx < 0 {
			break
		}
		fields := strings.Fields(string(stat[idx+1:]))
		if len(fields) < 2 {
			break
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			break
		}
		exe, _ := os.Readlink(filepath.Join(procRoot, p, "exe"))
		var args []string
		if cmdline, readErr := os.ReadFile(filepath.Join(procRoot, p, "cmdline")); readErr == nil {
			trimmed := strings.TrimRight(string(cmdline), "\x00")
			if trimmed != "" {
				args = strings.Split(trimmed, "\x00")
			}
		}
		out = append(out, kimiAncestor{exe: exe, args: args})
		pid = ppid
	}
	return out
}

func kimiPSAncestors(depth int) []kimiAncestor {
	ctx, cancel := context.WithTimeout(context.Background(), kimiBinaryTimeout)
	defer cancel()
	out, err := proc.CommandContext(ctx, "ps", "-ww", "-eo", "pid=,ppid=,args=").Output()
	if err != nil {
		return nil
	}
	return parseKimiPSOutput(out, os.Getppid(), depth)
}

func parseKimiPSOutput(out []byte, startPID, depth int) []kimiAncestor {
	type entry struct {
		ppid int
		cmd  string
	}
	table := map[int]entry{}
	for line := range strings.SplitSeq(string(out), "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		pidStr, rest, ok := cutSpaceField(s)
		if !ok {
			continue
		}
		ppidStr, cmd, ok := cutSpaceField(rest)
		if !ok {
			continue
		}
		pid, err1 := strconv.Atoi(pidStr)
		ppid, err2 := strconv.Atoi(ppidStr)
		if err1 != nil || err2 != nil {
			continue
		}
		table[pid] = entry{ppid: ppid, cmd: strings.TrimSpace(cmd)}
	}
	var ancestors []kimiAncestor
	pid := startPID
	seen := map[int]bool{}
	for i := 0; i < depth && pid > 1 && !seen[pid]; i++ {
		seen[pid] = true
		e, ok := table[pid]
		if !ok {
			break
		}
		ancestors = append(ancestors, kimiAncestor{
			cmdLine: e.cmd,
			args:    strings.Fields(e.cmd),
		})
		pid = e.ppid
	}
	return ancestors
}

func cutSpaceField(s string) (field, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, "", false
	}
	return s[:i], strings.TrimLeft(s[i:], " \t"), true
}
