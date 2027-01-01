package search

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestWordsNeedLowerAllByteValues(t *testing.T) {
	base := "abcdefghijklmnop"
	if wordsNeedLower(readUint64(base[:8]), readUint64(base[8:16])) {
		t.Fatalf("wordsNeedLower(%q) = true, want false", base)
	}
	var buf [16]byte
	for pos := range buf {
		for b := range 256 {
			for i := range buf {
				buf[i] = 'a'
			}
			buf[pos] = byte(b)
			s := string(buf[:])
			got := wordsNeedLower(readUint64(s[:8]), readUint64(s[8:16]))
			want := ('A' <= b && b <= 'Z') || b >= 0x80
			if got != want {
				t.Fatalf("pos=%d byte=0x%02x: wordsNeedLower = %v, want %v", pos, b, got, want)
			}
		}
	}
}

func TestRelevanceHitsWeightedBoundsMarathonToolOutputs(t *testing.T) {
	bulk := strings.Repeat("log line noise entry value=42\n", 4400) // ~132 KB
	ss := make([]model.Session, 20)
	wantByID := make(map[string]string, len(ss))
	for i := range ss {
		msgs := make([]model.Message, 0, 51)
		for range 50 {
			msgs = append(msgs, model.Message{Role: roleToolOutput, Text: bulk})
		}
		id := "s-" + strconv.Itoa(i)
		tail := "resolved retry budget backoff issue in session " + strconv.Itoa(i)
		wantByID[id] = tail
		msgs = append(msgs, model.Message{Role: "assistant", Text: tail})
		ss[i] = model.Session{ID: id, Messages: msgs}
	}

	start := time.Now()
	hits := RelevanceHitsWeighted(ss, []string{"retry", "budget", "backoff"}, nil)
	elapsed := time.Since(start)
	if len(hits) != len(ss) {
		t.Fatalf("got %d hits, want %d", len(hits), len(ss))
	}
	for _, h := range hits {
		want := wantByID[h.Session.ID]
		if len(h.Snippets) == 0 || !strings.Contains(h.Snippets[0], "retry budget backoff") {
			t.Fatalf("hit %s missing tail snippet: %+v", h.Session.ID, h.Snippets)
		}
		if len(h.quoted) == 0 || h.quoted[0] != want {
			t.Fatalf("hit %s quoted = %q, want %q", h.Session.ID, h.quoted, want)
		}
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("RelevanceHitsWeighted took %v, want <500ms", elapsed)
	}
}
