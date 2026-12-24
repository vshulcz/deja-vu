package app

import (
	"fmt"
	"io"
	"strings"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

const sessionIDPrefixMin = 6

// LooksLikeSessionID reports whether a query is shaped like a session id
// rather than search prose, requiring at least sessionIDPrefixMin runes,
// no whitespace, only ASCII letters/digits/hyphens/underscores, and at least
// one non-letter id marker so plain words are never treated as prefixes.
func LooksLikeSessionID(q string) bool {
	q = strings.TrimSpace(q)
	if len([]rune(q)) < sessionIDPrefixMin || strings.ContainsAny(q, " \t\n") {
		return false
	}
	marked := false
	for _, r := range q {
		switch {
		case r >= '0' && r <= '9', r == '-', r == '_':
			marked = true
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		default:
			return false
		}
	}
	return marked
}

// FormatSliceWindowNote formats the terminal note describing which slice of a
// session is shown. Empty when the whole session was printed without slicing.
func FormatSliceWindowNote(offset, returned, total int) string {
	if total == 0 {
		return "deja: this session has no messages to show"
	}
	if offset <= 0 && returned == total {
		return ""
	}
	if returned == 0 {
		return fmt.Sprintf("deja: --offset %d is past the end — the session has %d message%s", offset, total, pluralS(total))
	}
	first := offset + 1
	last := offset + returned
	if last >= total {
		return fmt.Sprintf("deja: showing message%s %d-%d of %d — the end of the session",
			pluralS(returned), first, last, total)
	}
	return fmt.Sprintf("deja: showing message%s %d-%d of %d — `--offset %d` reads the next slice",
		pluralS(returned), first, last, total, last)
}

// FormatClippedMessageNote returns the warning note when at least one message
// in the session was clipped at ingest, preferring per-session counts when
// available and falling back to fileClipped for pre-split stores.
func FormatClippedMessageNote(fileClipped int, sessionCounts map[string]int, sessionID string) string {
	if fileClipped <= 0 {
		return ""
	}
	n := fileClipped
	if sessionCounts != nil {
		n = sessionCounts[sessionID]
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("deja: %s stored short of what the transcript holds — the rest of %s is in the file itself",
		pluralMessages(n), pluralThem(n))
}

// ContextDigestCut is the footer line marking a trimmed context digest so
// callers know the session was shortened and how to read all of it.
func ContextDigestCut(id string) string {
	if id == "" {
		id = "<id>"
	}
	return "\n[digest trimmed to fit the ~8KB budget, the rest of this session left out — `deja show " + search.SafeLine(id) + "` in a shell prints all of it]\n"
}

// FitContextDigest trims text to budget while reserving ContextDigestCut(id) and
// backing up to a nearby newline when doing so preserves query words.
func FitContextDigest(text, query, id string, budget int) string {
	if len(text) <= budget {
		return text
	}
	cutLine := ContextDigestCut(id)
	if budget <= len(cutLine) {
		return utf8cut.Bytes(text, budget)
	}
	body := utf8cut.Bytes(text, budget-len(cutLine))
	if i := strings.LastIndexByte(body, '\n'); i > len(body)-400 && i > 0 {
		if shorter := body[:i]; keepsQuery(shorter, body, query) {
			body = shorter
		}
	}
	return body + cutLine
}

func keepsQuery(shorter, longer, query string) bool {
	for word := range strings.FieldsSeq(strings.ToLower(query)) {
		if len(word) < 3 {
			continue
		}
		if strings.Contains(strings.ToLower(longer), word) && !strings.Contains(strings.ToLower(shorter), word) {
			return false
		}
	}
	return true
}

func pluralMessages(n int) string {
	if n == 1 {
		return "one message was"
	}
	return fmt.Sprintf("%d messages were", n)
}

func pluralThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// BucketDayNote explains a note bucket's date when its messages fall on a
// different local day than the bucket id names, and returns empty otherwise.
func BucketDayNote(s model.Session) string {
	if s.Harness != "deja" || !strings.HasPrefix(s.ID, "deja-20") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(s.ID, "deja-"), "-")
	if len(parts) < 3 {
		return ""
	}
	day := strings.Join(parts[:3], "-")
	for _, m := range s.Messages {
		if m.Time.IsZero() {
			continue
		}
		if m.Time.Local().Format("2006-01-02") != day {
			return fmt.Sprintf("deja: %s in this id is the day the index was built in; the times below are this machine's — `deja index` regroups them", day)
		}
	}
	return ""
}

// FormatSpawnEdges writes parent/fork/spawn provenance lines for s and up to
// three direct children. quoteID formats parent IDs for shell display and
// defaults to the identity function when nil.
func FormatSpawnEdges(w io.Writer, s model.Session, children []model.Session, quoteID func(string) string) {
	if quoteID == nil {
		quoteID = func(id string) string { return id }
	}
	shortParent := digest.Short(s.Parent)
	switch {
	case s.Parent != "" && s.Kind == "fork":
		fmt.Fprintf(w, "deja: forked from %s — `deja show %s`\n", shortParent, quoteID(shortParent))
	case s.Parent != "":
		by := ""
		if s.Agent != "" {
			by = " as " + s.Agent
		}
		fmt.Fprintf(w, "deja: spawned from %s%s — `deja show %s`\n", shortParent, by, quoteID(shortParent))
	case model.LineageKind(s.Kind) && s.IsImported():
		fmt.Fprintf(w, "deja: %s session from another machine\n", s.Kind)
	case model.LineageKind(s.Kind):
		fmt.Fprintf(w, "deja: %s session — the harness records no parent for it\n", s.Kind)
	}
	if len(children) == 0 {
		return
	}
	const named = 3
	ids := make([]string, 0, min(named, len(children)))
	for _, c := range children[:min(named, len(children))] {
		ids = append(ids, digest.Short(c.ID))
	}
	rest := ""
	if len(children) > len(ids) {
		rest = fmt.Sprintf(" and %d more", len(children)-len(ids))
	}
	fmt.Fprintf(w, "deja: spawned %d session%s: %s%s\n", len(children), pluralS(len(children)), strings.Join(ids, ", "), rest)
}
