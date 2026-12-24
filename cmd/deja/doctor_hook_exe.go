package main

import (
	"os"
	"strings"

	"github.com/vshulcz/deja-vu/internal/doctor"
)

// dejaHookCommandMissing returns the deja binary a hook file runs when that
// binary is not there, and "" otherwise.
//
// The MCP check reads a server entry, where the binary is a field of its own.
// A hook is whatever the harness accepts: a command line, a `const DEJA = …`
// in a plugin deja generates, a path quoted inside a command. So this reads
// the path itself rather than the syntax around it — but only where the file
// is running it or binding it, because these files also carry text nobody
// executes. aider's is a digest of past sessions, and a transcript that once
// mentioned a checkout called deja would otherwise be read as a dead hook.
//
// Same reasoning as dejaCommandMissing for what is skipped: a bare name is the
// PATH's business, and a relative path resolves against wherever the reader is
// standing, so neither can be answered by a stat here. A path with a space in
// it is skipped too — the boundary that ends every other path ends that one in
// the middle, and saying nothing beats calling a working install broken.
func dejaHookCommandMissing(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return firstHookExeMatch(string(b), func(cand string) bool {
		_, err := os.Stat(cand)
		return err != nil
	})
}

func dejaHookCommandBroken(path string) (string, string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	var runErr string
	cand := firstHookExeMatch(string(b), func(c string) bool {
		if _, err := os.Stat(c); err != nil {
			return false
		}
		if msg := dejaBinaryRunErr(c); msg != "" {
			runErr = msg
			return true
		}
		return false
	})
	return cand, runErr
}

func firstHookExeMatch(text string, match func(string) bool) string {
	return doctor.FirstHookExeMatch(text, match)
}

// hookExeNote is the line a row prints under itself when the hook it just
// called wired runs a binary that is gone or fails to start. The install target
// is the -auto one: the plain target writes the MCP entry, and following advice
// that repairs a different file leaves the hook dead and doctor quiet about it
// (#2686).
func hookExeNote(path, target string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	if missing := dejaHookCommandMissing(path); missing != "" {
		return "runs " + missing + ", which is not there — `deja install " + target + "` rewrites it for this binary"
	}
	if broken, runErr := dejaHookCommandBroken(path); broken != "" {
		return "runs " + broken + ", which fails to start (" + runErr + ") — reinstall or run `deja install " + target + "`"
	}
	return ""
}
