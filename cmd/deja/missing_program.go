package main

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// Pre-tool detection for missing binaries. Session-start warnings about
// `command not found` are easily forgotten mid-session, and whole-command shape
// matching misses distinct invocations of the same absent binary, so the hook
// checks the leading command token directly before execution.
const (
	// missingProgramMinSessions is how many separate sessions have to have been
	// refused before deja says so. One is a machine that has changed since;
	// deja does not check whether the program is there now, and must not turn
	// a stale sighting into an instruction.
	missingProgramMinSessions = 2
	// missingProgramMaxTokens bounds how much of a compound is examined. Every
	// segment after the first ran in a state the ones before it made, but a
	// missing program refuses the same way wherever it stands.
	missingProgramMaxTokens = 12
)

// missingProgramLine says that a program in this command is not on this
// machine, or "" when every program in it has run here.
func missingProgramLine(dir, cmd string) string {
	pol := policy.Load()
	ex := sources.NewExcluder()
	allow := func(project string) bool {
		return !ex.Match(project) && policyAllowsProject(pol, policy.ActivationAuto, project)
	}
	for _, prog := range commandPrograms(cmd) {
		// Installed since. The sightings stay on file, and the line went on
		// saying the program was missing: over one machine's transcripts every
		// one of 56 such lines for docker and shellcheck was shown after the
		// binary was already there. Only this direction is checked — a program
		// the hook's PATH cannot see may still be missing for the agent's shell,
		// so not finding it changes nothing.
		if _, err := exec.LookPath(prog); err == nil {
			continue
		}
		_, sig, ok := index.FrictionSignature("command not found: " + prog)
		if !ok {
			continue
		}
		if n := index.FrictionSessions(dir, sig, allow); n >= missingProgramMinSessions {
			line := fmt.Sprintf("%s is not on this machine — %s ran into that.",
				prog, toolSessionCount(n))
			return line + missingProgramRemedy(dir, prog, allow)
		}
	}
	return ""
}

// missingProgramRemedy adds what this machine did instead, when what it did was
// simply to leave the program out.
//
// The line above states a fact and recommends nothing, and the note on this file
// says what that is worth: of the ten sessions told at session start that
// `timeout` was missing, nine ran it anyway. The store knows more than the fact.
// Both pairs recorded for `timeout` on this machine are the same command with
// the wrapper taken out — `timeout 12 launchctl kickstart …` followed by
// `launchctl kickstart …` — which is a remedy an agent can apply without reading
// another project's command line.
//
// Only that shape. A pair whose remedy is a different program ("use python3") is
// a claim about this machine's toolchain that one recorded run does not support,
// and a pair whose remedy is a diagnostic (`docker info | grep …`, which is what
// the store holds for docker) is not a remedy at all.
func missingProgramRemedy(dir, prog string, allow func(project string) bool) string {
	for _, p := range index.FixesFor(dir, "command not found: "+prog, 4, allow) {
		if sameCommandWithout(p.Failed, p.Command, prog) {
			return " The same command ran without it."
		}
	}
	return ""
}

// sameCommandWithout reports whether worked is failed with the program — and the
// argument a wrapper takes, like `timeout 90` — removed and nothing else
// changed.
func sameCommandWithout(failed, worked, prog string) bool {
	if failed == "" || worked == "" {
		return false
	}
	var kept []string
	dropNext := false
	found := false
	for f := range strings.FieldsSeq(strings.TrimPrefix(strings.TrimSpace(failed), "$ ")) {
		if dropNext {
			dropNext = false
			// A wrapper's first argument is its own — `timeout 90` — and the
			// next token after the program is dropped with it only when it is
			// not part of the work.
			if isWrapperArgument(f) {
				continue
			}
		}
		if f == prog {
			found = true
			dropNext = true
			continue
		}
		kept = append(kept, f)
	}
	if !found {
		return false
	}
	return strings.Join(kept, " ") == strings.Join(strings.Fields(strings.TrimPrefix(strings.TrimSpace(worked), "$ ")), " ")
}

// isWrapperArgument reports whether a token is the kind of argument a wrapper
// takes rather than part of the command it wraps: a duration, a signal, a
// number.
func isWrapperArgument(tok string) bool {
	if tok == "" || strings.HasPrefix(tok, "-") {
		return false
	}
	for i, r := range tok {
		if r >= '0' && r <= '9' {
			continue
		}
		// A trailing unit is part of a duration: 90s, 2m, 1h.
		if i > 0 && (r == 's' || r == 'm' || r == 'h' || r == '.') && i == len(tok)-1 {
			continue
		}
		return false
	}
	return true
}

// commandPrograms lists what a command line invokes: the first word of each
// segment, without the environment assignments and wrappers in front of it.
// A wrapper is listed too — `sudo` and `timeout` are programs that can be
// missing themselves, and `timeout` is the one this machine is missing most.
func commandPrograms(cmd string) []string {
	var out []string
	seen := map[string]bool{}
	for _, seg := range splitCommandSegments(stripCommandHeredocs(cmd)) {
		fields := strings.Fields(seg)
		if len(fields) > missingProgramMaxTokens {
			fields = fields[:missingProgramMaxTokens]
		}
		for _, f := range fields {
			if strings.Contains(f, "=") {
				continue
			}
			// A path is a program the machine either has or does not have at
			// that path, which is a different claim from "not installed", and
			// the wall is recorded under the bare name a shell reports.
			if strings.ContainsAny(f, "/$\"'`(){}<>") {
				break
			}
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
			break
		}
	}
	return out
}

// splitCommandSegments cuts a command line at unquoted, unescaped separators
// that start a new command (`|`, `;`, `&`, `&&`, `||`, newline), while keeping
// fd redirection ampersands (`2>&1`, `>&2`, `<&0`, `&>`) intact.
func splitCommandSegments(cmd string) []string {
	var out []string
	start := 0
	var quote byte
	escaped := false

	flush := func(end int) {
		if seg := strings.TrimSpace(cmd[start:end]); seg != "" {
			out = append(out, seg)
		}
	}

	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '\'', '"':
			quote = c
		case ';', '\n':
			flush(i)
			start = i + 1
		case '|':
			flush(i)
			if i+1 < len(cmd) && (cmd[i+1] == '|' || cmd[i+1] == '&') {
				i++
			}
			start = i + 1
		case '&':
			// Keep redirection forms like 2>&1, <&0, >&2, &>, and &>> intact.
			if (i > 0 && (cmd[i-1] == '>' || cmd[i-1] == '<')) || (i+1 < len(cmd) && cmd[i+1] == '>') {
				continue
			}
			flush(i)
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				i++
			}
			start = i + 1
		}
	}
	flush(len(cmd))
	return out
}

type heredocEnd struct {
	delim     string
	allowTabs bool
}

// stripCommandHeredocs drops heredoc body lines so data blocks passed to
// cat/python/sh are not scanned as invoked commands or touched repo files.
func stripCommandHeredocs(cmd string) string {
	if !strings.Contains(cmd, "<<") {
		return cmd
	}
	lines := strings.Split(cmd, "\n")
	out := make([]string, 0, len(lines))
	var pending []heredocEnd
	for _, line := range lines {
		if len(pending) > 0 {
			check := line
			if pending[0].allowTabs {
				check = strings.TrimLeft(check, "\t")
			}
			if check == pending[0].delim {
				pending = pending[1:]
			}
			continue
		}
		out = append(out, line)
		pending = append(pending, extractLineHeredocs(line)...)
	}
	return strings.Join(out, "\n")
}

func extractLineHeredocs(line string) []heredocEnd {
	var out []heredocEnd
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '\'', '"':
			quote = c
		case '<':
			if i+1 >= len(line) || line[i+1] != '<' {
				continue
			}
			// Ignore bash here-strings (<<<).
			if i+2 < len(line) && line[i+2] == '<' {
				i += 2
				continue
			}
			j := i + 2
			allowTabs := false
			if j < len(line) && line[j] == '-' {
				allowTabs = true
				j++
			}
			for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
				j++
			}
			delim, next := parseHeredocDelim(line, j)
			if delim != "" {
				out = append(out, heredocEnd{delim: delim, allowTabs: allowTabs})
			}
			i = next - 1
		}
	}
	return out
}

func parseHeredocDelim(line string, start int) (string, int) {
	var b strings.Builder
	i := start
	for i < len(line) {
		c := line[i]
		if c == ' ' || c == '\t' || c == ';' || c == '|' || c == '&' || c == '<' || c == '>' || c == ')' {
			break
		}
		if c == '\'' || c == '"' {
			q := c
			i++
			for i < len(line) && line[i] != q {
				b.WriteByte(line[i])
				i++
			}
			if i < len(line) {
				i++
			}
			continue
		}
		if c == '\\' && i+1 < len(line) {
			i++
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String(), i
}
