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

// lowerInto returns query.Lower(s), backed by buf when conversion is needed.
// The returned string must not be retained past the next reuse of buf.
func lowerInto(s string, buf []byte) (string, []byte) {
	for i := range len(s) {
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
