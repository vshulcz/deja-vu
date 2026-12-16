package search

import (
	"slices"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestBlameDropEmptyMirrorClonesCollapsesClonesOnlyWhenEmpty(t *testing.T) {
	target := BlameTarget{FullPath: "/work/app/internal/worker/queue.go", Base: "queue.go", Stem: "queue"}
	now := time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC)
	sharedQuote := "checked internal/worker/queue.go retry budget when queue fills above watermark"

	makeMsg := func(ts time.Time, text string) []model.Message {
		return []model.Message{
			{Role: "assistant", Text: text, Time: ts},
		}
	}

	sessions := []model.Session{
		{
			ID:       "ses_orig_1",
			Harness:  "claude",
			Project:  "/work/app",
			Title:    "Investigate retry backoff policy across worker queues",
			Updated:  now,
			Messages: makeMsg(now, sharedQuote),
		},
		{
			ID:       "ses_orig_1_mig_hermes",
			Harness:  "hermes",
			Project:  "/work/app",
			Title:    "Mirrored session with different title",
			Updated:  now.Add(-1 * time.Hour),
			Messages: makeMsg(now.Add(-1*time.Hour), sharedQuote),
		},
		{
			ID:       "20261031_y_2205a1e3",
			Harness:  "hermes",
			Project:  "/work/app",
			Title:    "  investigate retry   backoff policy across worker queues ",
			Updated:  now.Add(-2 * time.Hour),
			Messages: makeMsg(now.Add(-2*time.Hour), sharedQuote),
		},
		{
			ID:       "ses_same_harness_fork",
			Harness:  "claude",
			Project:  "/work/app",
			Title:    "Investigate retry backoff policy across worker queues",
			Updated:  now.Add(-3 * time.Hour),
			Messages: makeMsg(now.Add(-3*time.Hour), sharedQuote),
		},
		{
			ID:      "ses_writer_mig_clone",
			Harness: "hermes",
			Project: "/work/app",
			Title:   "Writer migration session with actual edit",
			Updated: now.Add(-4 * time.Hour),
			Messages: []model.Message{
				{Role: "assistant", Text: sharedQuote, Time: now.Add(-4 * time.Hour)},
				{Role: sources.RoleEdit, Text: "/work/app/internal/worker/queue.go\n10-12", Time: now.Add(-4 * time.Hour)},
			},
		},
		{
			ID:        "ses_lifecycle_mig_clone",
			Harness:   "hermes",
			Project:   "/work/app",
			Title:     "Lifecycle migration session rejected later",
			Lifecycle: model.LifecycleRejected,
			Updated:   now.Add(-5 * time.Hour),
			Messages:  makeMsg(now.Add(-5*time.Hour), sharedQuote),
		},
		{
			ID:       "ses_unique_mig_2",
			Harness:  "hermes",
			Project:  "/work/app",
			Title:    "Unique migration evidence",
			Updated:  now.Add(-6 * time.Hour),
			Messages: makeMsg(now.Add(-6*time.Hour), "internal/worker/queue.go drains dead letters synchronously on shutdown"),
		},
		{
			ID:       "ses_short_title",
			Harness:  "hermes",
			Project:  "/work/app",
			Title:    "short note",
			Updated:  now.Add(-7 * time.Hour),
			Messages: makeMsg(now.Add(-7*time.Hour), sharedQuote),
		},
	}

	hits := Blame(sessions, target, BlameOptions{All: true})
	gotIDs := make([]string, 0, len(hits))
	for _, h := range hits {
		gotIDs = append(gotIDs, h.Session.ID)
	}

	for _, dropped := range []string{"ses_orig_1_mig_hermes", "20261031_y_2205a1e3"} {
		if slices.Contains(gotIDs, dropped) {
			t.Errorf("expected empty mirror clone %q to be collapsed, got hits %v", dropped, gotIDs)
		}
	}
	for _, kept := range []string{
		"ses_orig_1",
		"ses_same_harness_fork",
		"ses_writer_mig_clone",
		"ses_lifecycle_mig_clone",
		"ses_unique_mig_2",
		"ses_short_title",
	} {
		if !slices.Contains(gotIDs, kept) {
			t.Errorf("expected non-empty or distinct session %q to be kept, got hits %v", kept, gotIDs)
		}
	}

	// When the clone is the sole matching hit, it must not be dropped.
	sole := Blame([]model.Session{sessions[1]}, target, BlameOptions{All: true})
	if len(sole) != 1 || sole[0].Session.ID != "ses_orig_1_mig_hermes" {
		t.Fatalf("expected sole _mig_ hit to remain visible, got %+v", sole)
	}
}
