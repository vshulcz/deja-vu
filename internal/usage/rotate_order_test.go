package usage

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// When every event is older than the window, rotation keeps the newest ones.
// It must write them back in the order they were appended: a clock that steps
// back appends an older stamp behind a newer one, and sorting by stamp on the
// way out rewrote the file's history (#6884).
func TestFallbackRotationKeepsAppendOrder(t *testing.T) {
	old := time.Now().UTC().Add(-2 * keepWindow)
	// repeat returns n copies of the same stamp offset.
	repeat := func(n int, at time.Duration) []time.Duration {
		return slices.Repeat([]time.Duration{at}, n)
	}
	// ids returns the file positions from..to-1.
	ids := func(from, to int) []int {
		var out []int
		for i := from; i < to; i++ {
			out = append(out, i)
		}
		return out
	}
	for _, c := range []struct {
		name string
		// stamps are offsets from old, in append order. An event's Bytes is its
		// position here.
		stamps []time.Duration
		want   []int
	}{
		{
			name:   "two out-of-order stamps",
			stamps: []time.Duration{time.Hour, 0},
			want:   []int{0, 1},
		},
		{
			name:   "the oldest stamp is dropped wherever it was appended",
			stamps: append(repeat(keepAtLeast, time.Hour), 0),
			want:   ids(0, keepAtLeast),
		},
		{
			name:   "an out-of-order survivor keeps its place",
			stamps: append([]time.Duration{2 * time.Hour, 0}, repeat(keepAtLeast-1, time.Hour)...),
			want:   append([]int{0}, ids(2, keepAtLeast+1)...),
		},
		{
			name:   "equal stamps drop the first appended",
			stamps: repeat(keepAtLeast+1, 0),
			want:   ids(1, keepAtLeast+1),
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := usageDir(t)
			p := Path(dir)
			// Padding that puts the log over the rotation trigger however few
			// events the case has.
			pad := strings.Repeat("x", rotateAt/len(c.stamps))
			for i, at := range c.stamps {
				appendEventForTest(t, dir, Event{
					Time: old.Add(at), Kind: KindRecall, Bytes: i, SessionIDs: []string{pad},
				})
			}
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Size() < rotateAt {
				t.Fatalf("the fixture is %d bytes, under the %d trigger", fi.Size(), rotateAt)
			}

			rotate(p)

			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]int, 0, len(c.want))
			for line := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
				var e Event
				if err := json.Unmarshal([]byte(line), &e); err != nil {
					t.Fatal(err)
				}
				got = append(got, e.Bytes)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("kept positions %v, want %v", got, c.want)
			}
		})
	}
}
