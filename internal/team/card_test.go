package team

import (
	"strings"
	"testing"
)

func TestValidateEvent(t *testing.T) {
	validBase := func() Event {
		return Event{
			V:          SchemaVersion,
			ID:         "tm_1234567890ab",
			Op:         OpUpsert,
			TeamID:     "acme",
			ProjectKey: "git.example.internal/acme/payments",
			Author:     "alex-1a2b3c",
			TS:         "2026-12-17T10:00:00Z",
			Kind:       KindDecision,
			TopicKey:   "db/pool",
			Summary:    "Cap PgBouncer transaction pool at 20 connections per worker",
			Body:       "## Context\nTransactions exhaust backend slots under burst traffic.\n",
			Status:     StatusVerified,
		}
	}

	t.Run("valid upsert passes", func(t *testing.T) {
		ev := validBase()
		if err := ValidateEvent(&ev); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("handoff defaults ttl_days to 14", func(t *testing.T) {
		ev := validBase()
		ev.Kind = KindHandoff
		ev.TTLDays = 0
		if err := ValidateEvent(&ev); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ev.TTLDays != DefaultHandoffTTLDays {
			t.Fatalf("TTLDays = %d, want %d", ev.TTLDays, DefaultHandoffTTLDays)
		}
	})

	t.Run("rejects multiline or overlong summary", func(t *testing.T) {
		ev := validBase()
		ev.Summary = "line one\nline two"
		if err := ValidateEvent(&ev); err == nil {
			t.Fatal("expected error for multiline summary")
		}

		ev = validBase()
		ev.Summary = strings.Repeat("я", MaxSummaryRunes+1)
		if err := ValidateEvent(&ev); err == nil {
			t.Fatal("expected error for summary exceeding 240 runes")
		}

		ev = validBase()
		ev.Summary = strings.Repeat("я", MaxSummaryRunes)
		if err := ValidateEvent(&ev); err != nil {
			t.Fatalf("expected 240-rune summary to pass, got %v", err)
		}
	})

	t.Run("rejects body over 4096 bytes", func(t *testing.T) {
		ev := validBase()
		ev.Body = strings.Repeat("a", MaxBodyBytes+1)
		if err := ValidateEvent(&ev); err == nil {
			t.Fatal("expected error for overlong body")
		}
	})

	t.Run("rejects unknown kind op and status", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			mod  func(*Event)
		}{
			{"bad op", func(e *Event) { e.Op = "delete" }},
			{"bad kind", func(e *Event) { e.Kind = "note" }},
			{"bad status", func(e *Event) { e.Status = "draft" }},
			{"empty summary", func(e *Event) { e.Summary = "   " }},
			{"retract without target", func(e *Event) { e.Op = OpRetract; e.TargetID = "" }},
		} {
			ev := validBase()
			tc.mod(&ev)
			if err := ValidateEvent(&ev); err == nil {
				t.Fatalf("%s: expected validation error", tc.name)
			}
		}
	})

	t.Run("valid retract passes without upsert fields", func(t *testing.T) {
		ev := Event{
			V:          SchemaVersion,
			Op:         OpRetract,
			TeamID:     "acme",
			ProjectKey: "git.example.internal/acme/payments",
			Author:     "alex-1a2b3c",
			TS:         "2026-12-17T10:05:00Z",
			TargetID:   "tm_1234567890ab",
		}
		if err := ValidateEvent(&ev); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.HasPrefix(ev.ID, "tm_") {
			t.Fatalf("generated ID = %q, want tm_ prefix", ev.ID)
		}
	})
}
