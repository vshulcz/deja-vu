package search

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
)

func TestWithoutOwnCreditExpandingLowercaseNoPanic(t *testing.T) {
	// 'Ⱥ' (U+023A) is 2 bytes, lowercases to 'ⱥ' (U+2C65) which is 3 bytes.
	// 'İ' (U+0130) is 2 bytes / 1 rune, lowercases to "i\u0307" (3 bytes / 2 runes).
	prefix := strings.Repeat("Ⱥİ", 30)
	in := prefix + " déjà vu: remembered earlier rule. Keep this sentence."
	got := withoutOwnCredit(in)
	if !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8 after withoutOwnCredit: %q", got)
	}
	if strings.Contains(got, "déjà vu:") {
		t.Fatalf("credit sentence not removed: %q", got)
	}
	if !strings.Contains(got, "Keep this sentence.") {
		t.Fatalf("trailing sentence lost: %q", got)
	}
}

func TestLineAroundExpandingLowercaseNoPanic(t *testing.T) {
	text := strings.Repeat("Ⱥİ", 50) + " targettoken appears here with enough trailing context to keep"
	got := lineAround(text, 60, []string{"targettoken"})
	if !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8 after lineAround: %q", got)
	}
	if !strings.Contains(got, "targettoken") {
		t.Fatalf("lineAround dropped target term: %q", got)
	}
}

func TestSearchMatchesHarnessQualifiedSession(t *testing.T) {
	sessions := []model.Session{
		{Harness: "claude", ID: "sess-123", Messages: []model.Message{{Role: "user", Text: "alpha needle"}}},
		{Harness: "codex", ID: "sess-123", Messages: []model.Message{{Role: "user", Text: "alpha needle"}}},
	}
	hits, err := Run(sessions, query.Options{Query: "alpha", Session: "claude:sess-1"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(hits) != 1 || hits[0].Session.Harness != "claude" {
		t.Fatalf("expected only claude hit, got %+v", hits)
	}
}
