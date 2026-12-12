package sources

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// rawZstdFrame is a frame holding text in one raw block: a single-segment
// header with a one-byte content size, then the block (RFC 8878 §3.1.1).
func rawZstdFrame(text string) []byte {
	f := []byte{0x28, 0xB5, 0x2F, 0xFD, 0x20, byte(len(text))}
	h := uint32(len(text))<<3 | 1 // last block, raw
	f = append(f, byte(h), byte(h>>8), byte(h>>16))
	return append(f, text...)
}

// skippableZstdFrame is a skippable frame with the given magic nibble whose
// header declares size and is followed by payload.
func skippableZstdFrame(nibble byte, size uint32, payload []byte) []byte {
	f := binary.LittleEndian.AppendUint32(nil, zstdSkippableMagic|uint32(nibble))
	f = binary.LittleEndian.AppendUint32(f, size)
	return append(f, payload...)
}

func checkZstdSplit(t *testing.T, raw []byte, want [][]byte, wantRest []byte) {
	t.Helper()
	frames, rest := zstdSplitFrames(raw)
	if len(frames) != len(want) {
		t.Fatalf("split into %d frames, want %d: %x", len(frames), len(want), frames)
	}
	for i := range want {
		if !bytes.Equal(frames[i], want[i]) {
			t.Errorf("frame %d = %x, want %x", i, frames[i], want[i])
		}
	}
	if !bytes.Equal(rest, wantRest) {
		t.Errorf("rest = %x, want %x", rest, wantRest)
	}
}

func TestZstdFramesSplitsStandardAndSkippableFrames(t *testing.T) {
	a, b := rawZstdFrame("aaaa line one\n"), rawZstdFrame("bbbb line two\n")
	// The payload holds a standard magic, which must not be read as a frame.
	payload := append([]byte("meta"), 0x28, 0xB5, 0x2F, 0xFD)
	skip := skippableZstdFrame(0x0F, uint32(len(payload)), payload)
	checkZstdSplit(t, bytes.Join([][]byte{a, skip, b}, nil), [][]byte{a, skip, b}, nil)

	if !ZstdAvailable() {
		return
	}
	out, stderr, err := zstdRun(bytes.Join([][]byte{a, skip, b}, nil))
	if err != nil || string(out) != "aaaa line one\nbbbb line two\n" {
		t.Errorf("zstd -d = %q, %v (%s): the hand-built frames are not valid", out, err, stderr)
	}
}

func TestZstdFramesResyncAtASkippableFrame(t *testing.T) {
	// A header whose block has the reserved type: not a frame.
	corrupt := []byte{0x28, 0xB5, 0x2F, 0xFD, 0x20, 0x05, 0x07, 0x00, 0x00, 'x'}
	skip := skippableZstdFrame(0x00, 2, []byte("ok"))
	b := rawZstdFrame("bbbb line two\n")
	checkZstdSplit(t, bytes.Join([][]byte{corrupt, skip, b}, nil), [][]byte{corrupt, skip, b}, nil)
}

func TestZstdFramesRejectTheReservedBit(t *testing.T) {
	b := rawZstdFrame("bbbb line two\n")
	// With the reserved bit set, the block size this header declares runs
	// through the whole of b: trusted, the frame would swallow it.
	bad := rawZstdFrame("aaaa")
	bad[4] |= 0x08
	h := uint32(4+len(b))<<3 | 1
	bad[6], bad[7], bad[8] = byte(h), byte(h>>8), byte(h>>16)

	if n := zstdFrameLen(append(bad, b...)); n != 0 {
		t.Errorf("zstdFrameLen = %d for a header with the reserved bit set, want 0", n)
	}
	checkZstdSplit(t, append(append([]byte{}, bad...), b...), [][]byte{bad, b}, nil)
}

func TestZstdFramesSkippableSizesDoNotWrap(t *testing.T) {
	for _, size := range []uint32{0x7FFFFFFF, 0x80000000, 0xFFFFFFF8, 0xFFFFFFFF} {
		raw := skippableZstdFrame(0x03, size, bytes.Repeat([]byte{0}, 16))
		if n := zstdFrameLen(raw); n != 0 {
			t.Errorf("size %#x: zstdFrameLen = %d of %d bytes, want 0", size, n, len(raw))
		}
		checkZstdSplit(t, raw, nil, raw)
	}
}

func TestZstdFramesKeepATruncatedBlockAsRest(t *testing.T) {
	a, b := rawZstdFrame("aaaa line one\n"), rawZstdFrame("bbbb line two\n")
	torn := b[:len(b)-3]
	checkZstdSplit(t, append(append([]byte{}, a...), torn...), [][]byte{a}, torn)
}

func FuzzZstdFrames(f *testing.F) {
	a, b := rawZstdFrame("aaaa line one\n"), rawZstdFrame("bbbb line two\n")
	f.Add(bytes.Join([][]byte{a, skippableZstdFrame(0x0F, 4, []byte{0x28, 0xB5, 0x2F, 0xFD}), b}, nil))
	f.Add(append(skippableZstdFrame(0x00, 0x80000000, nil), a...))
	f.Add(append([]byte{0x28, 0xB5, 0x2F, 0xFD, 0x28, 0x05, 0xF9, 0xFF, 0x0F}, b...))
	f.Add(a[:len(a)-1])
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, raw []byte) {
		if n := zstdFrameLen(raw); n < 0 || n > len(raw) {
			t.Fatalf("zstdFrameLen = %d of %d bytes", n, len(raw))
		}
		frames, rest := zstdSplitFrames(raw)
		var joined []byte
		for _, fr := range frames {
			if len(fr) == 0 {
				t.Fatal("an empty frame")
			}
			joined = append(joined, fr...)
		}
		// The split cuts and never drops or reorders a byte.
		if joined = append(joined, rest...); !bytes.Equal(joined, raw) {
			t.Fatalf("frames and rest do not add up to the input")
		}
	})
}
