package index

import (
	"path/filepath"
	"strings"
)

// shellOnlySigs are the signatures of text that only the shell's complaint
// about the command line carries: `(eval):1: == not found` after an `echo
// ===`, `zsh: parse error near ')'`, a program the shell could not find that
// this command does not run. Any command can trip one, so two failures that
// share it are not the same failure; on a real replay one such zsh error,
// seen in 125 sessions, gave every hint that had nothing to do with its
// failure. Empty when the command is unknown: then nothing can be compared.
func shellOnlySigs(text, command string, sigs map[uint64]bool) map[uint64]bool {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	shell := map[uint64]bool{}
	other := map[uint64]bool{}
	for raw := range strings.SplitSeq(text, "\n") {
		line, ok := FrictionLine(raw)
		if !ok {
			continue
		}
		h := frictionHash(line)
		if !sigs[h] {
			continue
		}
		if shellComplaint(raw, line, command) {
			shell[h] = true
		} else {
			other[h] = true
		}
	}
	for h := range other {
		delete(shell, h)
	}
	return shell
}

func timeoutOnlySigs(text string, sigs map[uint64]bool) map[uint64]bool {
	timeoutOnly := map[uint64]bool{}
	other := map[uint64]bool{}
	for raw := range strings.SplitSeq(text, "\n") {
		line, ok := FrictionLine(raw)
		if !ok {
			continue
		}
		h := frictionHash(line)
		if !sigs[h] {
			continue
		}
		if isGenericTimeoutOrKill(strings.ToLower(trimEnvelopeLabel(strings.TrimSpace(raw)))) {
			timeoutOnly[h] = true
		} else {
			other[h] = true
		}
	}
	for h := range other {
		delete(timeoutOnly, h)
	}
	return timeoutOnly
}

// shellComplaint reports a line the shell printed about the command line
// rather than an error a program printed. A missing program the command runs
// is that program's failure, and the same for every command that runs it.
func shellComplaint(raw, line, command string) bool {
	trimmed := trimEnvelopeLabel(strings.TrimSpace(raw))
	low := strings.ToLower(trimmed)
	if strings.Contains(low, "not a git repository") ||
		strings.Contains(low, "not a repository (or any of the parent directories)") ||
		isGenericTimeoutOrKill(low) {
		return true
	}
	if !shellSpoke(trimmed) {
		return false
	}
	if prog := missingProgram(line); prog != "" && runsProgram(command, prog) {
		return false
	}
	if pat := unmatchedGlob(line); pat != "" && strings.Contains(command, pat) {
		return false
	}
	return true
}

func isGenericTimeoutOrKill(low string) bool {
	for _, needle := range []string{
		"command timed out",
		"timed out after",
		"execution timed out",
		"context deadline exceeded",
		"signal: killed",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func unmatchedGlob(line string) string {
	for _, prefix := range []string{"no matches found: ", "bad pattern: "} {
		if _, pat, ok := strings.Cut(line, prefix); ok {
			return strings.TrimSpace(pat)
		}
	}
	return ""
}

var shellDiagnosticPhrases = []string{
	"no matches found",
	"bad pattern",
	"bad substitution",
	"syntax error near",
	"parse error near",
	"unbound variable",
	"command not found",
}

// IsShellDiagnostic reports whether text contains an error emitted by the
// shell itself (glob failure, syntax/parse error, bad substitution, zsh equals
// expansion, or missing command) (#5986).
func IsShellDiagnostic(text string) bool {
	for raw := range strings.SplitSeq(text, "\n") {
		trimmed := trimEnvelopeLabel(strings.TrimSpace(raw))
		if trimmed == "" {
			continue
		}
		low := strings.ToLower(trimmed)
		for _, p := range shellDiagnosticPhrases {
			if strings.Contains(low, p) {
				return true
			}
		}
		if shellSpoke(trimmed) && strings.HasSuffix(low, " not found") {
			return true
		}
		if norm := strings.ToLower(normalizeFriction(trimmed)); strings.HasPrefix(norm, "=") && strings.HasSuffix(norm, " not found") {
			return true
		}
	}
	return false
}

// shellSpoke reports a line that opens with a shell's name or position
// marker: `zsh:1:`, `(eval):2:`, `bash: line 3:`, `zsh: `.
func shellSpoke(l string) bool {
	if shellErrorPrefix(l) {
		return true
	}
	name, _, ok := strings.Cut(l, ": ")
	if !ok {
		return false
	}
	switch strings.ToLower(name) {
	case "zsh", "bash", "sh", "dash", "ksh", "fish", "(eval)", "(anon)", "-bash", "-zsh":
		return true
	}
	return false
}

// runsProgram reports whether command names prog as a word: `timeout 30 go
// vet` runs timeout though the work is go's.
func runsProgram(command, prog string) bool {
	for _, w := range strings.FieldsFunc(command, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == ';' || r == '|' || r == '&' || r == '(' || r == ')' || r == '`'
	}) {
		if filepath.Base(strings.Trim(w, `'"`)) == prog {
			return true
		}
	}
	return false
}

// sameFailingCommand reports whether command is the one p's error came from:
// the pair's failed command (or, for a pair that kept none, its remedy) is
// this one or this one corrected. Leading `cd` parts are dropped from both,
// so the checkout a command ran in decides nothing.
func sameFailingCommand(p FixPair, command string) bool {
	ref := p.Failed
	if ref == "" {
		ref = p.Command
	}
	a, b := withoutLeadingCd(ref), withoutLeadingCd(command)
	if a == "" || b == "" {
		return false
	}
	return a == b || repairedVariant(a, b)
}

func withoutLeadingCd(cmd string) string {
	parts := commandParts(withoutExitStatus(strings.TrimPrefix(strings.TrimSpace(cmd), "$ ")))
	for len(parts) > 0 && commandProgram(commandTokens(parts[0])) == "cd" {
		parts = parts[1:]
	}
	return strings.Join(parts, " && ")
}

// without is sigs less drop.
func without(sigs, drop map[uint64]bool) map[uint64]bool {
	out := make(map[uint64]bool, len(sigs))
	for h := range sigs {
		if !drop[h] {
			out[h] = true
		}
	}
	return out
}

var inlineSourceExts = map[string]bool{
	".go": true, ".py": true, ".js": true, ".mjs": true, ".cjs": true,
	".ts": true, ".tsx": true, ".jsx": true, ".rs": true, ".rb": true,
	".java": true, ".kt": true, ".c": true, ".cc": true, ".cpp": true,
	".h": true, ".hpp": true, ".sh": true, ".bash": true, ".zsh": true,
	".json": true, ".yaml": true, ".yml": true, ".toml": true, ".sql": true,
	".lua": true, ".php": true, ".pl": true,
}

// IsInlineOrBareSyntaxFailure reports whether a syntax/parse failure came from
// an inline snippet (`python3 -c`, `node -e`, `File "<string>"`, `[eval]:`) or
// is solely bare generic syntax-error boilerplate with no concrete source file.
func IsInlineOrBareSyntaxFailure(command, text string) bool {
	if strings.TrimSpace(text) == "" || hasConcreteSourcePathInOutput(text) {
		return false
	}
	inlineCmd := isInlineEvalCommand(command)
	if hasSyntaxParseDiagnostic(text) && (inlineCmd || hasInlineEvalPseudoFile(text)) {
		return true
	}
	if strings.TrimSpace(command) == "" || inlineCmd {
		return isBareGenericSyntaxOnlyOutput(text)
	}
	return false
}

func isInlineEvalCommand(cmd string) bool {
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	for _, seg := range strings.FieldsFunc(cmd, func(r rune) bool {
		return r == ';' || r == '|' || r == '&' || r == '\n'
	}) {
		toks := strings.Fields(seg)
		for len(toks) > 0 {
			head := toks[0]
			if strings.Contains(head, "=") && !strings.HasPrefix(head, "-") {
				toks = toks[1:]
				continue
			}
			base := strings.ToLower(filepath.Base(head))
			if base == "env" || base == "rtk" || base == "time" {
				toks = toks[1:]
				continue
			}
			if base == "uv" && len(toks) >= 2 && toks[1] == "run" {
				toks = toks[2:]
				continue
			}
			break
		}
		if len(toks) < 2 {
			continue
		}
		prog := strings.ToLower(filepath.Base(toks[0]))
		args := toks[1:]
		switch {
		case prog == "python" || prog == "python3" || strings.HasPrefix(prog, "python3."):
			if hasEvalFlag(args, "-c") {
				return true
			}
		case prog == "node" || prog == "nodejs" || prog == "bun":
			if hasEvalFlag(args, "-e", "--eval", "-p", "--print") {
				return true
			}
		case prog == "ruby" || prog == "perl" || prog == "lua":
			if hasEvalFlag(args, "-e") {
				return true
			}
		case prog == "php":
			if hasEvalFlag(args, "-r") {
				return true
			}
		}
	}
	return false
}

func hasEvalFlag(args []string, flags ...string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		for _, fl := range flags {
			if arg == fl || (strings.HasPrefix(fl, "--") && strings.HasPrefix(arg, fl+"=")) {
				return true
			}
		}
		if !strings.HasPrefix(arg, "-") {
			return false
		}
	}
	return false
}

func hasInlineEvalPseudoFile(text string) bool {
	low := strings.ToLower(text)
	for _, marker := range []string{
		`file "<string>"`,
		`file "<stdin>"`,
		`file '<string>'`,
		`file '<stdin>'`,
		"[eval]:",
		"[stdin]:",
		"-e:1:",
		"(eval):",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func hasSyntaxParseDiagnostic(text string) bool {
	low := strings.ToLower(text)
	for _, marker := range []string{
		"syntaxerror:",
		"indentationerror:",
		"taberror:",
		"unexpected eof while parsing",
		"unterminated string literal",
		"unexpected token",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func hasConcreteSourcePathInOutput(text string) bool {
	for raw := range strings.FieldsSeq(text) {
		tok := strings.Trim(raw, `"'`+"`()[]{},;")
		if tok == "" {
			continue
		}
		low := strings.ToLower(tok)
		if low == "<string>" || low == "<stdin>" || low == "[eval]" || low == "[stdin]" || low == "-e" || low == "(eval)" {
			continue
		}
		tok = trimTrailingLineCol(tok)
		if tok == "" || strings.ContainsAny(tok, "<>") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(tok))
		if inlineSourceExts[ext] {
			return true
		}
	}
	return false
}

func trimTrailingLineCol(tok string) string {
	tok = strings.TrimRight(tok, ":")
	for range 2 {
		idx := strings.LastIndexByte(tok, ':')
		if idx <= 0 || idx == len(tok)-1 {
			break
		}
		allDigits := true
		for i := idx + 1; i < len(tok); i++ {
			if tok[i] < '0' || tok[i] > '9' {
				allDigits = false
				break
			}
		}
		if !allDigits {
			break
		}
		tok = tok[:idx]
	}
	return tok
}

func isGenericSyntaxLine(low string) bool {
	for _, prefix := range []string{
		"syntaxerror: invalid syntax",
		"syntaxerror: unexpected eof",
		"syntaxerror: unterminated string",
		"syntaxerror: expected",
		"syntaxerror: invalid decimal",
		"syntaxerror: cannot assign",
		"indentationerror:",
		"taberror:",
	} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}

func isCaretPointerLine(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] != '^' && s[i] != '~' && s[i] != ' ' && s[i] != '\t' {
			return false
		}
	}
	return strings.ContainsAny(s, "^~")
}

func isBareGenericSyntaxOnlyOutput(text string) bool {
	sawSyntax := false
	for raw := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		low := strings.ToLower(trimmed)
		switch {
		case isGenericSyntaxLine(low):
			sawSyntax = true
		case low == "traceback (most recent call last):":
		case strings.HasPrefix(low, `file "<string>"`),
			strings.HasPrefix(low, `file "<stdin>"`),
			strings.HasPrefix(low, `file '<string>'`),
			strings.HasPrefix(low, `file '<stdin>'`):
		case isCaretPointerLine(trimmed):
		default:
			return false
		}
	}
	return sawSyntax
}
