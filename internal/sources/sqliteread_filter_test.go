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
