package main

import (
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/query"
)

// fixFallsBackToRecall answers a fix call that found no command with what the
// sessions said about the error instead.
//
// fix pairs an error with the command a session ran after it, so a session that
// wrote the remedy out in words holds no pair — and the answer was "no session
// on this machine ran a command after that error" over an index that held the
// fix, in the same words, one mode away. Measured in a 12-run A/B on a repo
// whose suite needs a token that is not in the tree: the runs with deja solved
// it 5 of 6, and the one failure is this — the model reached for fix, read the
// dead end and gave up, where recall on the same string answers (#3947).
//
// The lead line says which of the two answers this is. Under a fix call a page
// of sessions with no such line reads as commands to run, and these are not
// that: nobody ran them after this error.
func fixFallsBackToRecall(dir, errText string) (string, int) {
	if index.IsInlineOrBareSyntaxFailure("", errText) || !fixFallbackSpecificEnough(errText) {
		return "", 0
	}
	const lead = "No session ran a command after that error. What the sessions that hit it said about it:\n\n"
	text, sessions, _, _, err := recallTextResult(dir, errText, "", 0, 0, recallMCPBudget-recallFrameOverhead-len(lead))
	if err != nil || sessions == 0 || strings.TrimSpace(text) == "" {
		return "", 0
	}
	return frameRecall(lead + text), sessions
}

var fixFallbackBoilerplate = map[string]bool{
	"traceback": true, "most": true, "recent": true, "call": true, "last": true,
	"file": true, "line": true, "string": true, "stdin": true, "eval": true,
	"module": true, "error": true, "invalid": true, "syntax": true, "syntaxerror": true,
	"indentationerror": true, "taberror": true, "unexpected": true, "eof": true,
	"while": true, "parsing": true, "token": true, "command": true, "failed": true,
	"exit": true, "status": true, "code": true, "goroutine": true, "running": true,
	"fail": true,
}

func fixFallbackSpecificEnough(errText string) bool {
	if hasConcreteFileToken(errText) {
		return true
	}
	terms, phrases := query.QueryParts(errText)
	if len(phrases) > 0 {
		return true
	}
	distinct := 0
	seen := make(map[string]bool, len(terms))
	for _, t := range terms {
		low := strings.ToLower(strings.TrimSpace(t))
		if low == "" || fixFallbackBoilerplate[low] || seen[low] || isASCIIDigits(low) {
			continue
		}
		seen[low] = true
		distinct++
		if distinct >= 3 {
			return true
		}
	}
	return false
}

func hasConcreteFileToken(text string) bool {
	for raw := range strings.FieldsSeq(text) {
		tok := strings.Trim(raw, `"'`+"`()[]{},;")
		if tok == "" || strings.ContainsAny(tok, "<>") {
			continue
		}
		low := strings.ToLower(tok)
		if low == "[eval]" || low == "[stdin]" || low == "-e" || low == "(eval)" {
			continue
		}
		if strings.Contains(tok, "/") && !strings.HasPrefix(tok, "http://") && !strings.HasPrefix(tok, "https://") {
			return true
		}
		if ext := strings.ToLower(filepath.Ext(tok)); ext != "" && len(ext) <= 6 {
			switch ext {
			case ".go", ".py", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".rs", ".rb",
				".java", ".kt", ".c", ".cc", ".cpp", ".h", ".hpp", ".sh", ".json", ".yaml",
				".yml", ".toml", ".sql", ".lua", ".php", ".pl":
				return true
			}
		}
	}
	return false
}

func isASCIIDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}
