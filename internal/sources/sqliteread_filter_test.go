package sources

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestProgressFilterDropsProgressAtEOF(t *testing.T) {
	input := "Progress 10\n{\"id\":\"1\"}\nProgress 20"
	f := &progressFilter{r: bufio.NewReaderSize(strings.NewReader(input), 64<<10)}
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	want := "{\"id\":\"1\"}\n"
	if string(got) != want {
		t.Fatalf("got %q, want %q", string(got), want)
	}
}

func TestBadJSONErrorDistinguishesShellOutputFromMalformedRow(t *testing.T) {
	t.Run("unexpected shell output", func(t *testing.T) {
		f := &progressFilter{r: bufio.NewReaderSize(strings.NewReader("Progress pending\n"), 64<<10)}
		dec := json.NewDecoder(f)
		var v map[string]any
		err := dec.Decode(&v)
		if err == nil {
			t.Fatal("expected decode error")
		}
		r := &sqliteRead{filter: f}
		got := r.badJSONError(err).Error()
		if !strings.Contains(got, "bad sqlite json (unexpected shell output") || !strings.Contains(got, "Progress pending") {
			t.Fatalf("unexpected error diagnostic: %s", got)
		}
	})

	t.Run("malformed row JSON", func(t *testing.T) {
		f := &progressFilter{r: bufio.NewReaderSize(strings.NewReader("{\"id\":\n"), 64<<10)}
		dec := json.NewDecoder(f)
		var v map[string]any
		err := dec.Decode(&v)
		if err == nil {
			t.Fatal("expected decode error")
		}
		r := &sqliteRead{filter: f}
		got := r.badJSONError(err).Error()
		if !strings.Contains(got, "bad sqlite json (malformed row JSON)") {
			t.Fatalf("unexpected error diagnostic: %s", got)
		}
		if !errors.Is(r.badJSONError(err), err) {
			t.Fatal("badJSONError did not wrap original error")
		}
	})
}

// io.Copy reaches a destination by more than Write: through its ReadFrom, or
// its WriteString when the source is a strings.Reader. Both were promoted from
// bytes.Buffer and ignored the cap (#6882).
func TestCappedBufferKeepsItsCap(t *testing.T) {
	const input = "0123456789abcdef"
	tests := []struct {
		name string
		src  io.Reader
	}{
		{"by WriteString", strings.NewReader(input)},
		{"by ReadFrom", struct{ io.Reader }{strings.NewReader(input)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &cappedBuffer{max: 8}
			n, err := io.Copy(b, tt.src)
			if err != nil || n != int64(len(input)) {
				t.Fatalf("io.Copy = %d, %v; want all %d bytes taken", n, err, len(input))
			}
			if got := string(b.Bytes()); got != input[:8] {
				t.Errorf("kept %q, want %q", got, input[:8])
			}
		})
	}
}
