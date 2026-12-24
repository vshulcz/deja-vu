package sources

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/proc"
)

// zstdDecodeFile decompresses a file's frames through the zstd CLI, keeping
// what it can when one frame is bad (#4294).
//
// A log still being appended, or one whose writer died mid-frame, ends in a
// torn frame; a damaged one has a frame that does not decode, with good frames
// possibly after it. zstd stops at either, so on any failure the file is split
// at its frame headers. The whole frames are decoded in one run, and only when
// that fails is each decoded on its own. zstd's stderr is not trusted to tell
// the two apart: a corrupt block size reads as "premature end" in the middle of
// a file. Every frame lost counts as one unusable line in the ingest
// diagnostics, which names the file instead of the store. Only a file nothing
// decodes from is an error.
func zstdDecodeFile(path, harness string, raw []byte) ([]byte, error) {
	out, stderr, err := zstdRun(raw)
	if err == nil {
		return out, nil
	}
	frames, rest := zstdSplitFrames(raw)
	var kept []byte
	if len(frames) > 0 {
		var ferr error
		if kept, _, ferr = zstdRun(bytes.Join(frames, nil)); ferr != nil {
			kept = nil
			for _, f := range frames {
				dec, _, ferr := zstdRun(f)
				if ferr != nil {
					diagMalformedLine(path)
					continue
				}
				kept = append(kept, dec...)
			}
		}
	}
	if len(rest) > 0 {
		// A torn last frame: what zstd decodes of it before the cut is kept.
		dec, _, _ := zstdRun(rest)
		kept = append(kept, dec...)
		diagMalformedLine(path)
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("%s: zstd -d %s: %w: %s", harness, filepath.Base(path), err, stderr)
	}
	return kept, nil
}

const (
	maxZstdDecodeBytes = 128 << 20
	maxZstdStderrBytes = 64 << 10
)

var (
	zstdDecodeTimeout = 30 * time.Second
	errOutputLimit    = errors.New("output exceeds size limit")
)

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
	truncate bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		b.exceeded = true
		if b.truncate {
			return len(p), nil
		}
		return 0, errOutputLimit
	}
	if len(p) > rem {
		_, _ = b.buf.Write(p[:rem])
		b.exceeded = true
		if b.truncate {
			return len(p), nil
		}
		return rem, errOutputLimit
	}
	return b.buf.Write(p)
}

func runZstdDecode(in []byte) (out []byte, stderr string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), zstdDecodeTimeout)
	defer cancel()
	cmd := proc.CommandContext(ctx, "zstd", "-d", "-c", "-q")
	cmd.Stdin = bytes.NewReader(in)
	o := limitedBuffer{limit: maxZstdDecodeBytes}
	e := limitedBuffer{limit: maxZstdStderrBytes, truncate: true}
	cmd.Stdout = &o
	cmd.Stderr = &e
	err = cmd.Run()
	if o.exceeded {
		return nil, strings.TrimSpace(e.buf.String()), fmt.Errorf("zstd output exceeds %d bytes: %w", maxZstdDecodeBytes, errOutputLimit)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, strings.TrimSpace(e.buf.String()), fmt.Errorf("zstd timed out after %s: %w", zstdDecodeTimeout, ctx.Err())
	}
	return o.buf.Bytes(), strings.TrimSpace(e.buf.String()), err
}

func zstdRun(in []byte) (out []byte, stderr string, err error) {
	return runZstdDecode(in)
}

// zstdScan hands scan the decompressed bytes of the file at path as zstd writes
// them, so a large rollout costs a line's worth of memory rather than its whole
// size, twice over. The plaintext stays in a pipe, not in a temporary file. scan
// runs a second time, from memory, when zstd reports damage: it starts over.
func zstdScan(path, harness string, scan func(io.Reader) error) error {
	// Check before opening so a missing tool leaves the file retryable (#5061).
	if !ZstdAvailable() {
		diagNoZstd(path)
		return fmt.Errorf("%s: %s: %w", harness, filepath.Base(path), errNoZstd)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	cmd := proc.CommandContext(context.Background(), "zstd", "-d", "-c", "-q")
	cmd.Stdin = f
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	err = cmd.Start()
	if err != nil {
		return err
	}
	restoreDiag := diagMalformedMark(path)
	waited := false
	defer func() {
		// A scan error or panic must not leave zstd blocked on its stdout.
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	err = scan(out)
	if err != nil {
		return err
	}
	err = cmd.Wait()
	waited = true
	if err == nil {
		return nil
	}
	// Discard the partial parse and salvage frames as before. Only damaged
	// files pay for holding the compressed and decompressed bytes in memory.
	restoreDiag()
	plain, err := zstdDecoded(path, harness)
	if err != nil {
		return err
	}
	return scan(bytes.NewReader(plain))
}

const (
	zstdMagic = 0xFD2FB528
	// A skippable frame's magic is any of 0x184D2A50 through 0x184D2A5F.
	zstdSkippableMagic = 0x184D2A50
)

// zstdSplitFrames cuts a stream at its frame boundaries by reading the frame
// and block headers (RFC 8878 §3.1), without decoding anything. Where the
// headers do not add up to a whole frame, the cut moves to the next frame
// magic, standard or skippable, so a corrupt header loses its own frame, not
// the rest of the file. rest is what follows when no frame magic does: a torn
// frame, or bytes that are not a frame at all.
func zstdSplitFrames(raw []byte) (frames [][]byte, rest []byte) {
	for len(raw) > 0 {
		n := zstdFrameLen(raw)
		if n <= 0 {
			n = zstdNextMagic(raw)
			if n < 0 {
				return frames, raw
			}
		}
		frames = append(frames, raw[:n])
		raw = raw[n:]
	}
	return frames, nil
}

// zstdNextMagic is the offset of the first frame magic after raw's first byte,
// or -1 when there is none.
func zstdNextMagic(raw []byte) int {
	for i := 1; i+4 <= len(raw); i++ {
		if m := binary.LittleEndian.Uint32(raw[i:]); m == zstdMagic || m&0xFFFFFFF0 == zstdSkippableMagic {
			return i
		}
	}
	return -1
}

// zstdFrameLen is the length of the frame raw starts with, or 0 when raw does
// not hold a whole one.
func zstdFrameLen(raw []byte) int {
	if len(raw) < 8 {
		return 0
	}
	magic := binary.LittleEndian.Uint32(raw)
	if magic&0xFFFFFFF0 == zstdSkippableMagic {
		// A skippable frame: magic, a 4-byte size, then that many bytes. The
		// size is checked against what is left before it becomes an int: in a
		// 32-bit int, a size from 0x80000000 up wraps around.
		size := binary.LittleEndian.Uint32(raw[4:])
		if int64(size) > int64(len(raw))-8 {
			return 0
		}
		return 8 + int(size)
	}
	if magic != zstdMagic {
		return 0
	}
	fhd := raw[4]
	if fhd&0x08 != 0 {
		// The reserved bit is never set in a valid frame (RFC 8878
		// §3.1.1.1.1.4): the header is corrupt, and so is every offset read
		// from it, which could reach into the frame after.
		return 0
	}
	single := fhd&0x20 != 0
	pos := 5
	if !single {
		pos++ // window descriptor
	}
	pos += []int{0, 1, 2, 4}[fhd&0x03] // dictionary id
	switch fhd >> 6 {                  // frame content size
	case 0:
		if single {
			pos++
		}
	case 1:
		pos += 2
	case 2:
		pos += 4
	case 3:
		pos += 8
	}
	for {
		if len(raw)-pos < 3 {
			return 0
		}
		h := uint32(raw[pos]) | uint32(raw[pos+1])<<8 | uint32(raw[pos+2])<<16
		pos += 3
		last := h&1 != 0
		size := int(h >> 3)
		switch (h >> 1) & 3 {
		case 1: // RLE: one byte, repeated
			size = 1
		case 3: // reserved: not a frame
			return 0
		}
		// Each step is checked against what is left, not added first: in a
		// 32-bit int, pos+size near 2 GiB wraps negative.
		if size > len(raw)-pos {
			return 0
		}
		pos += size
		if last {
			break
		}
	}
	if fhd&0x04 != 0 {
		if len(raw)-pos < 4 {
			return 0
		}
		pos += 4 // content checksum
	}
	return pos
}
