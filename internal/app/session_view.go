package app

import (
	"fmt"
	"strings"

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
