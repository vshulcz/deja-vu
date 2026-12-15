package app

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/search"
)

// HowEntry aggregates one recurring command and its recorded run outcomes.
type HowEntry struct {
	Command   string
	Runs      int
	Sessions  map[string]bool
	Last      time.Time
	Outcomes  int
	Failures  int
	ExitCode  int
	MixedExit bool
}

// HowRenderOptions controls terminal vs MCP formatting in WriteHowEntries.
type HowRenderOptions struct {
	Human             bool
	StripDollarPrompt bool
	Color             bool
	BoldPrefix        string
	DimPrefix         string
	ResetSuffix       string
}

// FailedEveryTime reports whether every run has a recorded non-zero exit status.
func (e HowEntry) FailedEveryTime() bool {
	return e.Outcomes > 0 && e.Outcomes == e.Runs && e.Failures == e.Outcomes
}

// HighFailRate reports whether at least half of recorded outcomes failed.
func (e HowEntry) HighFailRate() bool {
	return e.Outcomes > 0 && e.Failures*2 >= e.Outcomes
}

// FailureNote formats the warning suffix when every recorded run failed.
func (e HowEntry) FailureNote() string {
	if !e.FailedEveryTime() {
		return ""
	}
	what := "every run recorded here failed"
	if e.Runs == 1 {
		what = "the one run recorded here failed"
	}
	if e.MixedExit {
		return " · " + what
	}
	return fmt.Sprintf(" · %s (exit %d)", what, e.ExitCode)
}

// FirstCommandLine returns the first line of s while preserving internal whitespace.
func FirstCommandLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	return s
}

// HowScreenCommand bounds s to 80 runes for a single terminal or MCP line.
func HowScreenCommand(s string) string {
	r := []rune(s)
	if len(r) <= 80 {
		return s
	}
	return string(r[:80]) + "…"
}

func foldCommandWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func isCommandWordRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// CommandMentions reports whether lowercased command text low mentions lowercased term.
// Single alphanumeric words require word boundaries; terms containing separators match
// directly or with collapsed whitespace.
func CommandMentions(low, term string) bool {
	if term == "" {
		return false
	}
	if strings.ContainsFunc(term, func(r rune) bool { return !isCommandWordRune(r) }) {
		if strings.Contains(low, term) {
			return true
		}
		if strings.ContainsFunc(term, unicode.IsSpace) {
			return strings.Contains(foldCommandWhitespace(low), foldCommandWhitespace(term))
		}
		return false
	}
	for at := 0; ; {
		i := strings.Index(low[at:], term)
		if i < 0 {
			return false
		}
		i += at
		beforeOK := i == 0 || !isCommandWordRune(rune(low[i-1]))
		end := i + len(term)
		afterOK := end == len(low) || !isCommandWordRune(rune(low[end]))
		if beforeOK && afterOK {
			return true
		}
		at = i + 1
	}
}

// HowDirectMatch reports whether the leading command segment (after any setup
// prefix such as cd, export, source, or dot) mentions every query term.
func HowDirectMatch(cmd string, terms []string) bool {
	if len(terms) == 0 {
		return true
	}
	head := strings.TrimPrefix(strings.TrimSpace(cmd), "$ ")
	for {
		head = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(head), "$ "))
		low := strings.ToLower(head)
		if !strings.HasPrefix(low, "cd ") &&
			!strings.HasPrefix(low, "export ") &&
			!strings.HasPrefix(low, "source ") &&
			!strings.HasPrefix(low, ". ") {
			break
		}
		andIdx := strings.Index(head, "&&")
		semiIdx := strings.IndexByte(head, ';')
		if andIdx < 0 && semiIdx < 0 {
			break
		}
		switch {
		case andIdx >= 0 && (semiIdx < 0 || andIdx < semiIdx):
			head = strings.TrimSpace(head[andIdx+2:])
		case semiIdx >= 0:
			head = strings.TrimSpace(head[semiIdx+1:])
		}
	}
	if idx := strings.Index(head, "&&"); idx >= 0 {
		head = head[:idx]
	}
	if idx := strings.IndexAny(head, ";\n"); idx >= 0 {
		head = head[:idx]
	}
	low := strings.ToLower(head)
	for _, t := range terms {
		if !CommandMentions(low, strings.ToLower(t)) {
			return false
		}
	}
	return true
}

// SortHowEntries orders recurring commands with failing commands demoted, direct
// matches preferred for non-empty terms, and session count, recency, and name as ties.
func SortHowEntries(entries []HowEntry, terms []string) {
	var direct map[string]bool
	if len(terms) > 0 {
		direct = make(map[string]bool, len(entries))
		for i := range entries {
			direct[entries[i].Command] = HowDirectMatch(entries[i].Command, terms)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if fi, fj := entries[i].FailedEveryTime(), entries[j].FailedEveryTime(); fi != fj {
			return !fi
		}
		if hi, hj := entries[i].HighFailRate(), entries[j].HighFailRate(); hi != hj {
			return !hi
		}
		if direct != nil {
			if di, dj := direct[entries[i].Command], direct[entries[j].Command]; di != dj {
				return di
			}
		}
		if len(entries[i].Sessions) != len(entries[j].Sessions) {
			return len(entries[i].Sessions) > len(entries[j].Sessions)
		}
		if !entries[i].Last.Equal(entries[j].Last) {
			return entries[i].Last.After(entries[j].Last)
		}
		return entries[i].Command < entries[j].Command
	})
}

// CollapseHowScreenEntries merges entries that render to the same truncated
// screen command line, preserving first-seen order without mutating input maps.
func CollapseHowScreenEntries(entries []HowEntry) []HowEntry {
	if len(entries) <= 1 {
		return entries
	}
	out := make([]HowEntry, 0, len(entries))
	byScreen := make(map[string]int, len(entries))
	for _, e := range entries {
		key := search.SafeCommand(HowScreenCommand(e.Command))
		if idx, ok := byScreen[key]; ok {
			dst := &out[idx]
			dst.Runs += e.Runs
			for sid, v := range e.Sessions {
				if v {
					dst.Sessions[sid] = true
				}
			}
			if e.Last.After(dst.Last) {
				dst.Last = e.Last
			}
			prevFailures := dst.Failures
			dst.Outcomes += e.Outcomes
			dst.Failures += e.Failures
			switch {
			case e.MixedExit:
				dst.MixedExit = true
			case e.Failures > 0 && prevFailures == 0:
				dst.ExitCode = e.ExitCode
			case e.Failures > 0 && prevFailures > 0 && e.ExitCode != dst.ExitCode:
				dst.MixedExit = true
			}
			continue
		}
		cloned := e
		cloned.Sessions = make(map[string]bool, len(e.Sessions))
		for sid, v := range e.Sessions {
			if v {
				cloned.Sessions[sid] = true
			}
		}
		byScreen[key] = len(out)
		out = append(out, cloned)
	}
	return out
}

// WriteHowEntries renders up to limit formatted entries to w.
func WriteHowEntries(w io.Writer, entries []HowEntry, limit int, lastSep string, opts HowRenderOptions) {
	entries = CollapseHowScreenEntries(entries)
	for i, e := range entries {
		if i >= limit {
			break
		}
		when := ""
		if !e.Last.IsZero() {
			if opts.Human {
				when = lastSep + search.DisplayDate(e.Last)
			} else {
				when = lastSep + e.Last.Local().Format("2006-01-02")
			}
		}
		cmd := search.SafeCommand(HowScreenCommand(e.Command))
		if opts.StripDollarPrompt {
			cmd = strings.TrimPrefix(cmd, "$ ")
		}
		if opts.Color {
			cmd = opts.BoldPrefix + cmd + opts.ResetSuffix
		}
		_, _ = fmt.Fprintf(w, "%s\n", cmd)
		ran := fmt.Sprintf("  ran %s in %s%s%s", PluralRuns(e.Runs), PluralSessions(len(e.Sessions)), when, e.FailureNote())
		if opts.Color {
			ran = opts.DimPrefix + ran + opts.ResetSuffix
		}
		_, _ = fmt.Fprintln(w, ran)
	}
}

// HowCapNote returns the truncation sentence when found exceeds limit.
func HowCapNote(found, limit int, raise string) string {
	if found <= limit {
		return ""
	}
	return fmt.Sprintf("showing %d of %d — %s", limit, found, raise)
}

// PluralRuns formats a run count for prose summaries.
func PluralRuns(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

// PluralSessions formats a session count for prose summaries.
func PluralSessions(n int) string {
	if n == 1 {
		return "1 session"
	}
	return fmt.Sprintf("%d sessions", n)
}
