package index

import (
	"regexp"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
)

// A command the shell could not run is a different kind of failure from one
// that ran and failed. `(eval):1: == not found`, `gh: command not found` and
// `No module named 'requests'` say nothing about the code the session was
// working on; they say the line itself could not start. What answers one is
// that line again in a form that runs — the word quoted, the wrapper dropped,
// another program doing the same job — and never the next file the session
// happened to change.
//
// Measured over the repeat failures of 60 days on one machine: of 166 Claude
// moments deja held an answer for 100, and 9 helped, all of them `timeout`
// dropped from a command that then worked. The `== not found` wall alone was 57
// moments, and deja answered it with "changed next:" and a file that had
// nothing to do with it, mined from whatever the session edited after it.

// envPhrases are how an interpreter says the program or module named in the
// line is not there. Already friction phrases; here they mark the class.
// Windows' cmd and PowerShell and Go's os/exec say it in their own words.
var envPhrases = []string{
	"command not found", "no module named", "modulenotfounderror",
	"is not recognized as an internal or external command",
	"is not recognized as the name of a cmdlet",
	"executable file not found in $path", "executable file not found in %path%",
}

// commandLevelFailure reports whether the error in text is the shell or an
// interpreter refusing to start the command, rather than the command running
// and failing. line is the normalised friction line found in text.
func commandLevelFailure(text, line string) bool {
	low := strings.ToLower(line)
	for _, p := range envPhrases {
		if strings.Contains(low, p) {
			return true
		}
	}
	// POSIX sh and dash say only `sh: 1: gh: not found`, which is no phrase
	// of its own: "not found" is any program's complaint about its input.
	if missingProgram(line) != "" {
		return true
	}
	// The shell's own position marker is stripped from the stored line, so
	// the raw line it came from is what says the shell printed it.
	for raw := range strings.SplitSeq(text, "\n") {
		if !shellErrorPrefix(raw) {
			continue
		}
		if l, ok := FrictionLine(raw); ok && l == line {
			return true
		}
	}
	return false
}

var missingProgramRE = []*regexp.Regexp{
	// zsh: `command not found: gh`.
	regexp.MustCompile(`command not found: ([\w.+-]+)`),
	// bash: `gh: command not found`, `bash: line 9: gh: command not found`.
	regexp.MustCompile(`([\w.+-]+): command not found`),
	// POSIX sh, dash and busybox ash: `sh: 1: gh: not found`, `sh: gh: not
	// found`. Only after a shell's name: `config.yaml: not found` is a
	// program saying its input is missing.
	regexp.MustCompile(`(?:^|[\s/(])(?:sh|ash|dash|bash|ksh|mksh|zsh)(?:\s*:\s*(?:line\s+)?\d+)?\s*:\s*([\w.+/~-]+): not found`),
	// Windows cmd: `'gh' is not recognized as an internal or external command`.
	regexp.MustCompile(`'([^']+)' is not recognized as an internal or external command`),
	// PowerShell: `The term 'gh' is not recognized as the name of a cmdlet`.
	regexp.MustCompile(`'([^']+)' is not recognized as the name of a cmdlet`),
	// Go's os/exec: `exec: "gh": executable file not found in $PATH`.
	regexp.MustCompile(`exec: "([^"]+)": executable file not found in (?:\$PATH|%PATH%)`),
}

// missingProgram is the program an error says the shell could not find, or "".
// It is the name the program goes by, without the directory the diagnostic
// may have named it in.
func missingProgram(line string) string {
	for _, re := range missingProgramRE {
		if m := re.FindStringSubmatch(line); m != nil {
			if prog := programBase(m[1]); prog != "" {
				return prog
			}
		}
	}
	return ""
}

// programBase is a program's name without the directory it was found or
// called in, on Unix or Windows.
func programBase(p string) string {
	p = strings.TrimSpace(p)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return p
}

// programKey is what two spellings of one program share: `/usr/local/bin/gh`,
// `C:\tools\gh.exe` and `gh` all run gh. The .exe suffix is dropped in any
// case, as Windows matches it.
func programKey(p string) string {
	p = programBase(p)
	if n := len(p) - len(".exe"); n > 0 && strings.EqualFold(p[n:], ".exe") {
		p = p[:n]
	}
	return p
}

// sameProgram reports whether a and b name one program however each was
// spelled.
func sameProgram(a, b string) bool {
	a, b = programKey(a), programKey(b)
	return a != "" && a == b
}

// partProgram is the program a part of a command line runs, with the
// wrappers in front of it and their flags dropped: `nice -n 10 gh` runs gh.
func partProgram(part string) string {
	return commandProgram(unwrapped(commandTokens(part)))
}

// commandRunningBefore is the line that ran prog in the nearest command above
// i, within the window a remedy is looked for in. The line, not the command's
// first: `/bin/bash: line 9: gh: command not found` came out of a script whose
// ninth line called gh. With no program to go by it is the nearest command's
// first line: `No module named 'requests'` names no program, and the batch it
// came out of ran that command a few records up.
func commandRunningBefore(ms []model.Message, i int, prog string) string {
	outputs := 1
	for k := i - 1; k >= 0 && k >= i-fixLookAhead; k-- {
		if ms[k].Role == roleToolOutput {
			outputs++
			continue
		}
		if ms[k].Role == "user" {
			return ""
		}
		if ms[k].Role != roleCommand {
			continue
		}
		if prog == "" {
			if outputs > 1 && !commandBatchCovers(ms, k, outputs) && !commandFailed(ms[k].Text) && k+1 < i && ms[k+1].Role == roleToolOutput && !outputReadsAsFailure(ms[k+1].Text) {
				return ""
			}
			return strings.TrimSpace(withoutExitStatus(firstLineOf(ms[k].Text)))
		}
		for line := range strings.SplitSeq(ms[k].Text, "\n") {
			line = strings.TrimSpace(withoutExitStatus(line))
			for _, part := range commandParts(line) {
				if sameProgram(partProgram(part), prog) {
					return line
				}
			}
		}
	}
	return ""
}

// envRemedy reports whether cmd answers a command-level failure of failed:
// the same command in a form that runs, or the missing program's job done by
// another one.
func envRemedy(line, failed, cmd string) (repaired, substituted bool) {
	failed, cmd = strings.TrimSpace(withoutExitStatus(failed)), strings.TrimSpace(withoutExitStatus(cmd))
	if repairedVariant(failed, cmd) {
		return true, false
	}
	// `cd wt && timeout 30 go test ./x` is repaired by `cd wt && go test ./x`,
	// and the shared `cd` made the program of both sides a navigation the rule
	// above turns away. What changed is after it. The wrapper the shell could
	// not find is not part of the comparison either: `timeout 90 make check`
	// and `make check` share two words of four, and they are the same command.
	a, b := withoutSharedLead(commandParts(failed), commandParts(cmd))
	if len(a) > 0 && len(b) > 0 {
		x, y := withoutWrappers(a), withoutWrappers(b)
		if x == y && failed != cmd || repairedVariant(x, y) {
			return true, false
		}
	}
	return false, substitutedProgram(line, failed, cmd)
}

// withoutWrappers joins the parts back with each one's wrapper dropped: the
// `timeout 90` and `nohup` in front of the program that does the work, with
// whatever flags the wrapper took, and the environment set for it.
func withoutWrappers(parts []string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.Join(unwrapped(commandTokens(p)), " "))
	}
	return strings.Join(out, " && ")
}

// unwrapped drops the wrappers in front of the program a command runs, one
// after another: `env FOO=1 timeout -k 5 30 nice -n 10 make check` runs make.
// A wrapper with nothing left to run after it is the program itself and
// stays.
func unwrapped(t []string) []string {
	for len(t) > 0 {
		rest, ok := withoutWrapper(t)
		if !ok || len(rest) == 0 {
			break
		}
		t = rest
	}
	return t
}

// wrapperValueFlags are the options of each wrapper that take their value as
// the next word: `timeout -k 5 30`, `stdbuf -o L`, `nice -n 10`, `env -u HOME`.
// Every other option is one word: `-oL`, `--signal=KILL`, `--preserve-status`.
var wrapperValueFlags = map[string]map[string]bool{
	"timeout":  {"-k": true, "--kill-after": true, "-s": true, "--signal": true},
	"gtimeout": {"-k": true, "--kill-after": true, "-s": true, "--signal": true},
	"stdbuf":   {"-i": true, "-o": true, "-e": true, "--input": true, "--output": true, "--error": true},
	"nice":     {"-n": true, "--adjustment": true},
	"env":      {"-u": true, "--unset": true, "-C": true, "--chdir": true},
}

// withoutWrapper drops the one wrapper t opens with, and reports whether
// there was one.
func withoutWrapper(t []string) ([]string, bool) {
	switch w := t[0]; w {
	case "time", "nohup", "exec", "command":
		return t[1:], true
	case "timeout", "gtimeout", "stdbuf", "nice", "env":
		i := 1
		for i < len(t) && strings.HasPrefix(t[i], "-") && (len(t[i]) > 1 || w == "env") {
			if t[i] == "--" {
				i++
				break
			}
			if w == "env" && (t[i] == "-S" || strings.HasPrefix(t[i], "--split-string")) {
				// The command is the quoted string -S splits, not the
				// words that follow here.
				return t, false
			}
			if wrapperValueFlags[w][t[i]] {
				i++
			}
			i++
		}
		if w == "env" {
			for i < len(t) && envAssignment(t[i]) {
				i++
			}
		}
		// timeout takes the duration before the command; the others may
		// have been handed a number the way timeout is.
		if i < len(t) && isDurationToken(t[i]) && w != "env" {
			i++
		} else if w == "timeout" || w == "gtimeout" {
			return t, false
		}
		if i > len(t) {
			i = len(t)
		}
		return t[i:], true
	}
	if envAssignment(t[0]) {
		return t[1:], true
	}
	return t, false
}

// envAssignment reports a NAME=value word, the environment set for the
// program after it.
func envAssignment(t string) bool {
	name, _, ok := strings.Cut(t, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// withoutSharedLead drops the leading parts two commands have in common.
func withoutSharedLead(a, b []string) ([]string, []string) {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	return a[i:], b[i:]
}

// substituteMinShared is how many words the replacement has to keep from the
// line it replaces. One is a coincidence: `gh auth status` and `git status`
// share "status" and nothing else. Two is the same repository and issue, the
// same package and path — `gh api repos/o/r/issues/131` answered by `git clone
// https://github.com/o/r`.
const substituteMinShared = 2

func searchOrInspectProgram(prog string) bool {
	switch strings.ToLower(strings.TrimSpace(prog)) {
	case "rg", "ag", "ack", "fd", "fdfind", "bat", "batcat", "exa", "eza", "lsd", "tree", "jq", "yq", "grep", "find", "cat", "head", "tail", "ls":
		return true
	}
	return false
}

// substitutedProgram reports whether cmd does the missing program's job with
// another program: the part of the failing line that ran the missing program,
// and a part of cmd that runs something else on mostly the same arguments.
func substitutedProgram(line, failed, cmd string) bool {
	missing := missingProgram(line)
	if missing == "" {
		return false
	}
	missingIsViewer := searchOrInspectProgram(missing)
	// Every part that ran it: `gh auth status && gh api repos/o/r/issues/1`
	// failed on the first and meant the second.
	want := map[string]bool{}
	for _, part := range commandParts(failed) {
		if sameProgram(partProgram(part), missing) {
			if ViewerCommand(part) {
				missingIsViewer = true
			}
			for t := range argumentTerms(part, programKey(missing)) {
				want[t] = true
			}
		}
	}
	if len(want) < substituteMinShared {
		return false
	}
	for _, part := range commandParts(cmd) {
		prog := programKey(partProgram(part))
		if prog == "" || sameProgram(prog, missing) || navigationCommands[prog] {
			continue
		}
		if !missingIsViewer && ViewerCommand(part) {
			continue
		}
		shared := 0
		for t := range argumentTerms(part, prog) {
			if want[t] {
				shared++
			}
		}
		if shared >= substituteMinShared {
			return true
		}
	}
	return false
}

var argumentTermRE = regexp.MustCompile(`[A-Za-z0-9_]{3,}`)

// argumentTerms are the words a command works on, without the program that
// runs it and without the ones every command line carries.
func argumentTerms(part, prog string) map[string]bool {
	out := map[string]bool{}
	prog = strings.ToLower(prog)
	for _, t := range argumentTermRE.FindAllString(strings.ToLower(part), -1) {
		if t == prog || fixCommonTerms[t] || urlNoise[t] {
			continue
		}
		out[t] = true
	}
	return out
}

// urlNoise is what any URL or API call spells, and proves nothing about two
// commands addressing the same thing.
var urlNoise = map[string]bool{
	"www": true, "com": true, "org": true, "api": true, "json": true,
	"application": true, "accept": true, "github": true, "vnd": true,
}
