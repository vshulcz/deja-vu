package app

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/search"
)

// FixEntry holds one fix-pair row ready for CLI or MCP rendering.
type FixEntry struct {
	Error     string
	When      time.Time
	Edit      string
	Symbol    string
	Why       string
	DiffLines []string
	Command   string
	Failed    string
	Candidate bool
}

// FormatFixWhen formats a fix-pair date suffix for CLI or MCP headings.
func FormatFixWhen(when time.Time, mcp bool) string {
	if when.IsZero() {
		return ""
	}
	day := when.Local().Format("2006-01-02")
	if mcp {
		return " (" + day + ")"
	}
	return " · " + day
}

// WriteEditContextLine renders symbol and rationale lines below an edit remedy.
func WriteEditContextLine(w io.Writer, symbol, why string) {
	sym := search.SafeLine(strings.TrimSpace(symbol))
	why = search.SafeLine(strings.TrimSpace(why))
	switch {
	case sym != "" && why != "":
		fmt.Fprintf(w, "    in %s: %s\n", sym, why)
	case sym != "":
		fmt.Fprintf(w, "    in %s\n", sym)
	case why != "":
		fmt.Fprintf(w, "    why: %s\n", why)
	}
}

// WriteFixEntries renders fix entries in CLI (mcp=false) or MCP (mcp=true) format.
func WriteFixEntries(w io.Writer, entries []FixEntry, mcp bool) {
	for _, e := range entries {
		when := FormatFixWhen(e.When, mcp)
		fmt.Fprintf(w, "%s%s\n", search.SafeLine(e.Error), when)
		if e.Edit != "" {
			// An edit is not something to run, so report the changed file instead.
			changed := "changed next"
			if e.Candidate {
				changed = "changed next, unconfirmed"
			}
			fmt.Fprintf(w, "  %s: %s\n", changed, search.SafePath(e.Edit))
			WriteEditContextLine(w, e.Symbol, e.Why)
			for _, dl := range e.DiffLines {
				fmt.Fprintf(w, "    %s\n", dl)
			}
			continue
		}
		ran := "ran next"
		if e.Candidate {
			// Single-session evidence is unconfirmed; tell the reader explicitly.
			ran = "ran next, unconfirmed"
		}
		fmt.Fprintf(w, "  %s: %s\n", ran, search.SafeCommand(e.Command))
		// Show the failing predecessor so repaired remedies make immediate sense.
		if e.Failed != "" {
			fmt.Fprintf(w, "  after this failed: %s\n", search.SafeCommand(e.Failed))
		}
	}
}

// LooksLikePastedErrorLine tells a mistyped flag from a pasted terminal error
// line that starts with dashes (such as "--- FAIL: TestX (0.01s)").
func LooksLikePastedErrorLine(arg string) bool {
	return strings.HasPrefix(arg, "--- ") || strings.ContainsAny(arg, " \t")
}
