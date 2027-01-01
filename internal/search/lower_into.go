package search

import (
	"sync"
	"unicode/utf8"
	"unsafe"

	"github.com/vshulcz/deja-vu/internal/query"
)

const maxPooledLowerCap = 256 * 1024

var lowerBufPool = sync.Pool{New: func() any {
	b := make([]byte, 0, 4096)
	return &b
}}

func getLowerBuf() *[]byte {
	bp := lowerBufPool.Get().(*[]byte) //nolint:forcetypeassert // pool holds only *[]byte
	*bp = (*bp)[:0]
	return bp
}

func putLowerBuf(bp *[]byte) {
	if bp == nil || cap(*bp) == 0 || cap(*bp) > maxPooledLowerCap {
		return
	}
	*bp = (*bp)[:0]
	lowerBufPool.Put(bp)
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func readUint64(s string) uint64 {
	if len(s) < 8 {
		return 0
	}
	return uint64(s[0]) | uint64(s[1])<<8 | uint64(s[2])<<16 | uint64(s[3])<<24 |
		uint64(s[4])<<32 | uint64(s[5])<<40 | uint64(s[6])<<48 | uint64(s[7])<<56
}

func wordsNeedLower(w0, w1 uint64) bool {
	a0 := w0 & 0x7f7f7f7f7f7f7f7f
	u0 := (a0 + 0x3f3f3f3f3f3f3f3f) ^ (a0 + 0x2525252525252525)
	a1 := w1 & 0x7f7f7f7f7f7f7f7f
	u1 := (a1 + 0x3f3f3f3f3f3f3f3f) ^ (a1 + 0x2525252525252525)
	return ((w0 | u0 | w1 | u1) & 0x8080808080808080) != 0
}

// lowerInto returns query.Lower(s), backed by buf when conversion is needed.
// The returned string must not be retained past the next reuse of buf.
func lowerInto(s string, buf []byte) (string, []byte) {
	i := 0
	for ; i+16 <= len(s); i += 16 {
		if wordsNeedLower(readUint64(s[i:i+8]), readUint64(s[i+8:i+16])) {
			break
		}
	}
	for ; i < len(s); i++ {
		c := s[i]
		if ('A' <= c && c <= 'Z') || c >= utf8.RuneSelf {
			buf = buf[:0]
			if cap(buf) < len(s)+8 {
				buf = make([]byte, 0, len(s)+8)
			}
			buf = append(buf, s[:i]...)
			for j := i; j < len(s); {
				b := s[j]
				if b < utf8.RuneSelf {
					if 'A' <= b && b <= 'Z' {
						b += 'a' - 'A'
					}
					buf = append(buf, b)
					j++
					continue
				}
				r, w := utf8.DecodeRuneInString(s[j:])
				buf = utf8.AppendRune(buf, query.LowerRune(r))
				j += w
			}
			return unsafe.String(unsafe.SliceData(buf), len(buf)), buf //nolint:gosec // transient lowercased view backed by buf
		}
	}
	return s, buf
}
