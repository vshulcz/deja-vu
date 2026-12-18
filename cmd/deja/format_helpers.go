package main

import (
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/nfcfold"
	"github.com/vshulcz/deja-vu/internal/termwidth"
)

// plural keeps singular/plural counts grammatical in output lines.
func plural(n int) string { return pluralS(n) }

// pluralY is pluralS for words ending in -y: one query, two queries.
func pluralY(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// briefTitleMax is the default terminal title column cap used to avoid wrapping
// a 60-column pane while preserving full lines on hook-context.
const briefTitleMax = 44

func trimBriefTitleTo(t string, most int) string {
	t = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, t)
	t = nfcfold.Compose(strings.Join(strings.Fields(t), " "))
	if termwidth.Columns(t) > most {
		return termwidth.Cut(t, most) + "…"
	}
	return t
}

// printableWidth is briefWidth for a writer that may not be a terminal at all.
// A pipe gets zero, which callers read as "do not cut", unless COLUMNS was
// explicitly exported.
func printableWidth(w io.Writer) int {
	if os.Getenv("COLUMNS") != "" {
		return briefWidth()
	}
	f, ok := w.(*os.File)
	if !ok || !briefWanted(f) {
		return 0
	}
	return briefWidth()
}

func briefWidth() int {
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n >= 20 && n <= 400 {
		return n
	}
	if n, ok := terminalWidth(); ok && n >= 20 && n <= 400 {
		return n
	}
	return 80
}

func fileThere(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// joinBlocks puts two newline-ended blocks one after the other.
func joinBlocks(a, b string) string {
	if a == "" {
		return b
	}
	return strings.TrimRight(a, "\n") + "\n" + b
}
