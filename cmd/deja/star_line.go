package main

import (
	"os"
	"path/filepath"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/usage"
)

// starText is the one sentence deja says about itself, once per index: on a
// session start once the built note has been shown (humanNotes) and real
// memory has been served. deja has no telemetry and no account, so a star is
// the only signal that reaches the project from a machine that uses it. Once,
// because the second time it is a nag, and a nag costs more than a star is worth.
const starText = "if deja helped, star it: https://github.com/vshulcz/deja-vu · gh repo star vshulcz/deja-vu"

func starPromptShown(dir string) bool {
	if _, err := os.Stat(dir + ".starnote"); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(dir, "star-tip-shown")); err == nil {
		return true
	}
	return false
}

func starEarned(dir string) bool {
	v := usage.ValueCounts(dir)
	return v.Total >= 5 || (v.Active >= 1 && v.Total >= 3)
}

// starLine returns the sentence the first time it is asked for a given index
// and "" after that. The marker sits beside the index like .builtnote and
// .weeknote, so a rebuild does not repeat it and a second machine gets its own.
func starLine(dir string) string {
	if starPromptShown(dir) {
		return ""
	}
	if err := atomicfile.Write(dir+".starnote", []byte("1\n"), 0o600); err != nil {
		return ""
	}
	return starText
}

// cliStarTipAsk lets CLI tests bypass maybeStarTip's test.v guard.
var cliStarTipAsk = maybeStarTip

// cliStarTip wraps maybeStarTip so CLI surfaces stay quiet once the
// one-time hook star note (.starnote) has already been shown.
func cliStarTip(dir string, served int) string {
	return cliStarTipLine(dir, served, cliStarTipAsk)
}

func cliStarTipLine(dir string, served int, ask func(string, int) string) string {
	if starPromptShown(dir) {
		return ""
	}
	return ask(dir, served)
}
