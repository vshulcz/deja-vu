package main

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSyncStreamLineWriterChunkBoundaries(t *testing.T) {
	input := "first line\r\nsecond\tline — café 🚀\nthird without newline"

	var expected []string
	wWhole := newLineWriter(func(s string) { expected = append(expected, s) })
	if _, err := wWhole.Write([]byte(input)); err != nil {
		t.Fatalf("whole write: %v", err)
	}
	if err := wWhole.Close(); err != nil {
		t.Fatalf("whole close: %v", err)
	}

	for _, chunkSize := range []int{1, 2, 3, 5, 17} {
		var got []string
		w := newLineWriter(func(s string) { got = append(got, s) })
		data := []byte(input)
		for off := 0; off < len(data); off += chunkSize {
			end := off + chunkSize
			if end > len(data) {
				end = len(data)
			}
			if _, err := w.Write(data[off:end]); err != nil {
				t.Fatalf("chunk=%d write: %v", chunkSize, err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatalf("chunk=%d close: %v", chunkSize, err)
		}
		if strings.Join(got, "\n") != strings.Join(expected, "\n") {
			t.Fatalf("chunk=%d mismatch:\n got: %q\nwant: %q", chunkSize, got, expected)
		}
	}
}

func TestSyncStreamLineWriterOversizedUTF8Boundary(t *testing.T) {
	// Place a 4-byte UTF-8 rune ("🚀", F0 9F 9A 80) straddling remoteStreamHoldMax+1
	// so the first write exceeds remoteStreamHoldMax mid-rune.
	for split := 1; split <= 3; split++ {
		prefix := bytes.Repeat([]byte("a"), remoteStreamHoldMax+1-split)
		runeBytes := []byte("🚀") // 4 bytes
		suffix := []byte("tail\n")

		firstChunk := append(append([]byte{}, prefix...), runeBytes[:split]...)
		secondChunk := append(append([]byte{}, runeBytes[split:]...), suffix...)

		var chunks []string
		w := newLineWriter(func(s string) { chunks = append(chunks, s) })

		if _, err := w.Write(firstChunk); err != nil {
			t.Fatalf("split=%d first write: %v", split, err)
		}
		if len(chunks) != 1 {
			t.Fatalf("split=%d expected 1 emergency flush, got %d", split, len(chunks))
		}
		if !utf8.ValidString(chunks[0]) {
			t.Fatalf("split=%d emergency flush produced invalid UTF-8", split)
		}
		if w.buf.Len() != split {
			t.Fatalf("split=%d expected %d trailing bytes held in buf, got %d", split, split, w.buf.Len())
		}

		if _, err := w.Write(secondChunk); err != nil {
			t.Fatalf("split=%d second write: %v", split, err)
		}
		if err := w.Close(); err != nil {
			t.Fatalf("split=%d close: %v", split, err)
		}
		if len(chunks) != 2 {
			t.Fatalf("split=%d expected 2 emitted chunks, got %d", split, len(chunks))
		}
		if !utf8.ValidString(chunks[1]) {
			t.Fatalf("split=%d continuation produced invalid UTF-8", split)
		}
		reassembled := chunks[0] + chunks[1]
		want := string(prefix) + "🚀tail"
		if reassembled != want {
			t.Fatalf("split=%d reassembled mismatch: got len=%d want len=%d", split, len(reassembled), len(want))
		}
	}
}

func TestSyncStreamLineWriterCRLFAcrossWrites(t *testing.T) {
	var got []string
	w := newLineWriter(func(s string) { got = append(got, s) })
	if _, err := w.Write([]byte("alpha\r")); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no emit before LF, got %q", got)
	}
	if _, err := w.Write([]byte("\nbeta\r")); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "alpha" || got[1] != "beta" {
		t.Fatalf("unexpected lines: %q", got)
	}
}

func FuzzLineWriter(f *testing.F) {
	f.Add([]byte("hello\nworld\r\n"), uint8(1))
	f.Add([]byte("café 🚀 日本語\nline2"), uint8(2))
	f.Add(append(bytes.Repeat([]byte("x"), remoteStreamHoldMax-1), []byte("🚀\n")...), uint8(3))
	f.Add(append(bytes.Repeat([]byte("é"), remoteStreamHoldMax/2+10), []byte("\nend")...), uint8(7))

	f.Fuzz(func(t *testing.T, data []byte, chunkSeed uint8) {
		chunkSize := int(chunkSeed%16) + 1

		var wholeOut []string
		wWhole := newLineWriter(func(s string) { wholeOut = append(wholeOut, s) })
		_, _ = wWhole.Write(data)
		_ = wWhole.Close()

		var chunkOut []string
		wChunk := newLineWriter(func(s string) { chunkOut = append(chunkOut, s) })
		for off := 0; off < len(data); off += chunkSize {
			end := off + chunkSize
			if end > len(data) {
				end = len(data)
			}
			_, _ = wChunk.Write(data[off:end])
		}
		_ = wChunk.Close()

		if utf8.Valid(data) {
			for i, s := range chunkOut {
				if !utf8.ValidString(s) {
					t.Fatalf("chunk %d produced invalid UTF-8 on valid UTF-8 input (chunkSize=%d)", i, chunkSize)
				}
			}
		}

		// When the input does not trigger an emergency flush, chunked writes must
		// match whole-input writes line for line; when an emergency flush splits
		// a single >64 KiB line, concatenating the emitted fragments must still
		// preserve all bytes (modulo trimmed \r\n).
		if len(data) <= remoteStreamHoldMax {
			if len(chunkOut) != len(wholeOut) {
				t.Fatalf("line count mismatch: got %d want %d (chunkSize=%d)", len(chunkOut), len(wholeOut), chunkSize)
			}
			for i := range wholeOut {
				if chunkOut[i] != wholeOut[i] {
					t.Fatalf("line %d mismatch: got %q want %q", i, chunkOut[i], wholeOut[i])
				}
			}
		} else {
			if strings.Join(chunkOut, "") != strings.Join(wholeOut, "") {
				t.Fatalf("oversized reassembly mismatch (chunkSize=%d)", chunkSize)
			}
		}
	})
}
