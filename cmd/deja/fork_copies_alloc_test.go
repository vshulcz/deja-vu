package main

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestCopyMessageShapesAndDropCopiedHitsAlloc(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	epoch := time.Unix(0, 0).UTC()

	// Verify shape sensitivity before running allocation checks.
	sensitivity := []model.Session{
		{ID: "base", Messages: []model.Message{{Role: "user", Time: epoch, Text: "hello"}}},
		{ID: "same", Messages: []model.Message{{Role: "user", Time: epoch, Text: "hello"}}},
		{ID: "zero-time", Messages: []model.Message{{Role: "user", Time: time.Time{}, Text: "hello"}}},
		{ID: "diff-role", Messages: []model.Message{{Role: "assistant", Time: epoch, Text: "hello"}}},
		{ID: "diff-text", Messages: []model.Message{{Role: "user", Time: epoch, Text: "world"}}},
		{ID: "colon-a", Messages: []model.Message{{Role: "a:0", Time: epoch, Text: "b"}}},
		{ID: "colon-b", Messages: []model.Message{{Role: "a", Time: epoch, Text: "0:b"}}},
	}
	shapes := copyMessageShapes(sensitivity)
	if shapes[0] != shapes[1] {
		t.Fatalf("identical messages got different shapes: %v", shapes)
	}
	for i := 2; i < len(shapes); i++ {
		if shapes[i] == shapes[0] {
			t.Fatalf("variant %d collapsed onto base shape: %v", i, shapes)
		}
	}
	if shapes[5] == shapes[6] {
		t.Fatalf("delimiter collision between colon-a and colon-b: %v", shapes)
	}

	const (
		numSessions = 8
		numMessages = 40
		msgSize     = 32 * 1024
	)
	pad := strings.Repeat("x", msgSize-32)
	ss := make([]model.Session, numSessions)
	for i := range ss {
		msgs := make([]model.Message, numMessages)
		for j := range msgs {
			msgs[j] = model.Message{
				Role: "assistant",
				Time: t0.Add(time.Duration(j) * time.Second),
				Text: fmt.Sprintf("s%02d-m%02d-%s", i, j, pad),
			}
		}
		ss[i] = model.Session{
			Harness:  "claude",
			ID:       fmt.Sprintf("sess-%d", i),
			Started:  t0,
			Messages: msgs,
		}
	}

	allocs := testing.AllocsPerRun(3, func() {
		got := copyMessageShapes(ss)
		if len(got) != numSessions {
			t.Fatalf("len(shapes)=%d, want %d", len(got), numSessions)
		}
	})
	if allocs >= 64 {
		t.Fatalf("copyMessageShapes allocs=%.1f, want < 64", allocs)
	}

	_ = copyMessageShapes(ss)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range 3 {
		got := copyMessageShapes(ss)
		if len(got) != numSessions {
			t.Fatalf("len(shapes)=%d, want %d", len(got), numSessions)
		}
	}
	runtime.ReadMemStats(&after)
	shapeBytes := (after.TotalAlloc - before.TotalAlloc) / 3
	if shapeBytes >= 64*1024 {
		t.Fatalf("copyMessageShapes allocated %d bytes/call, want < 65536", shapeBytes)
	}

	// Build hits that share their first timestamped turn so dropCopiedHits compares them.
	sharedFirst := model.Message{Role: "user", Time: t0, Text: "shared-first-" + pad}
	hits := make([]search.Hit, numSessions)
	for i := range hits {
		n := numMessages
		if i == 0 {
			n++
		}
		msgs := make([]model.Message, n)
		msgs[0] = sharedFirst
		for j := 1; j < numMessages; j++ {
			if i == 0 || i == 1 {
				msgs[j] = model.Message{
					Role: "assistant",
					Time: t0.Add(time.Duration(j) * time.Second),
					Text: fmt.Sprintf("common-m%02d-%s", j, pad),
				}
				continue
			}
			msgs[j] = model.Message{
				Role: "assistant",
				Time: t0.Add(time.Duration(j) * time.Second),
				Text: fmt.Sprintf("h%02d-m%02d-%s", i, j, pad),
			}
		}
		started := t0
		if i == 0 {
			last := msgs[numMessages-1]
			msgs[numMessages-1] = model.Message{
				Role: "assistant",
				Time: t0.Add(500 * time.Millisecond),
				Text: "source-extra-" + pad,
			}
			msgs[numMessages] = last
		}
		if i == 1 {
			started = t0.Add(time.Second)
		}
		hits[i] = search.Hit{
			Session: model.Session{
				Harness:  "claude",
				ID:       fmt.Sprintf("hit-%d", i),
				Started:  started,
				Messages: msgs,
			},
			Score: float64(numSessions - i),
		}
	}

	kept := dropCopiedHits("", hits)
	gotIDs := make([]string, 0, len(kept))
	for _, h := range kept {
		gotIDs = append(gotIDs, h.Session.ID)
	}
	wantIDs := []string{"hit-0", "hit-2", "hit-3", "hit-4", "hit-5", "hit-6", "hit-7"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("dropCopiedHits kept=%v, want %v", gotIDs, wantIDs)
	}

	runtime.ReadMemStats(&before)
	for range 3 {
		got := dropCopiedHits("", hits)
		if len(got) != len(wantIDs) {
			t.Fatalf("len(kept)=%d, want %d", len(got), len(wantIDs))
		}
	}
	runtime.ReadMemStats(&after)
	dropBytes := (after.TotalAlloc - before.TotalAlloc) / 3
	if dropBytes >= 512*1024 {
		t.Fatalf("dropCopiedHits allocated %d bytes/call, want < 524288", dropBytes)
	}
}

func TestNormDedupTextDifferentialAndZeroAlloc(t *testing.T) {
	refNorm := func(s string) (string, bool) {
		trimmed := strings.TrimSpace(s)
		low := strings.ToLower(trimmed)
		truncated := false
		for _, suf := range truncationSuffixes {
			if strings.HasSuffix(low, suf) {
				trimmed = strings.TrimSpace(trimmed[:len(trimmed)-len(suf)])
				truncated = true
				break
			}
		}
		return strings.Join(strings.Fields(trimmed), " "), truncated
	}

	cases := []string{
		"",
		"   ",
		"hello world",
		"  hello   world \t\n foo  ",
		"prefix\u00a0middle\u2003tail\u3000end",
		"bad \xff\xfe  utf8   text",
		"some msg [... TRUNCATED]  ",
		"some msg\t...[truncated]",
		"some msg ... [Truncated]",
		"some msg [TRUNCATED]",
		"multiple\n\nlines   here [truncated]",
	}
	for _, tc := range cases {
		got, _, gotTrunc := normDedupTextRunes(tc)
		want, wantTrunc := refNorm(tc)
		if got != want || gotTrunc != wantTrunc {
			t.Fatalf("normDedupTextRunes(%q) = (%q, %v), want (%q, %v)", tc, got, gotTrunc, want, wantTrunc)
		}
	}

	clean := "already collapsed plain ascii message without tabs or newlines"
	allocs := testing.AllocsPerRun(10, func() {
		got, _, trunc := normDedupTextRunes(clean)
		if trunc || got != clean {
			t.Fatalf("unexpected result: (%q, %v)", got, trunc)
		}
	})
	if allocs != 0 {
		t.Fatalf("normDedupTextRunes clean allocs=%.1f, want 0", allocs)
	}
}
