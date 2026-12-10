package tui

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/nfcfold"
	"github.com/vshulcz/deja-vu/internal/termwidth"
)

// Style is how a run of text draws. A zero colour keeps what the cell already
// had, so text written over a filled surface keeps the surface.
type Style struct {
	FG, BG  Color
	Bold    bool
	Italic  bool
	Reverse bool
}

type cell struct {
	fg Color
	bg Color
	r  rune // 0 marks the right half of a wide rune
	b  bool
	it bool
	rv bool
	mc bool // true when extra combining marks live in Canvas.comb
}

// Canvas is one frame, cell by cell. Screens draw into it; the terminal
// compares it with the last frame and writes only the rows that changed.
type Canvas struct {
	W, H  int
	cells []cell
	comb  map[int]string // cell index -> uncomposed combining marks
}

const (
	// firstMarkOrFormat is U+00AD (SOFT HYPHEN, category Cf), the lowest rune
	// in unicode.Mn, unicode.Me, or unicode.Cf.
	firstMarkOrFormat = 0x00ad
	maxPooledLineBuf  = 1 << 20
)

var lineBufPool sync.Pool

// NewCanvas is a blank w by h canvas, at least one cell each way.
func NewCanvas(w, h int) *Canvas {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	cells := make([]cell, w*h)
	for i := range cells {
		cells[i].r = ' '
	}
	return &Canvas{W: w, H: h, cells: cells}
}

func (c *Canvas) rowSlice(y int) ([]cell, int) {
	if y < 0 || y >= c.H {
		return nil, -1
	}
	off := y * c.W
	return c.cells[off : off+c.W], off
}

// unpairRow blanks the other half of a wide rune about to lose one of its two
// cells. Left whole, the row came out a column longer or shorter than the
// screen and everything after it shifted.
func unpairRow(row []cell, x int) {
	if row[x].r == 0 {
		if x > 0 {
			row[x-1].r = ' '
			row[x-1].mc = false
		}
		return
	}
	if x+1 < len(row) && row[x+1].r == 0 {
		row[x+1].r = ' '
		row[x+1].mc = false
	}
}

// Fill paints a rectangle with a background and clears its text.
func (c *Canvas) Fill(x, y, w, h int, bg Color) {
	if w <= 0 || h <= 0 {
		return
	}
	x0, x1 := max(x, 0), min(x+w, c.W)
	y0, y1 := max(y, 0), min(y+h, c.H)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	blank := cell{r: ' ', bg: bg}
	for yy := y0; yy < y1; yy++ {
		row := c.cells[yy*c.W : (yy+1)*c.W]
		unpairRow(row, x0)
		unpairRow(row, x1-1)
		for xx := x0; xx < x1; xx++ {
			row[xx] = blank
		}
	}
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// Put writes s at (x, y), stopping before column end, and returns the column
// after the last one written. It does not wrap.
func (c *Canvas) Put(x, y int, s string, st Style, end int) int {
	if isASCII(s) {
		return c.putASCII(x, y, s, st, min(end, c.W))
	}
	return c.putComposed(x, y, nfcfold.Compose(s), st, min(end, c.W))
}

func (c *Canvas) putASCII(x, y int, s string, st Style, lim int) int {
	row, _ := c.rowSlice(y)
	for i := range len(s) {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			continue
		}
		if x+1 > lim {
			break
		}
		if row != nil && x >= 0 {
			unpairRow(row, x)
			p := &row[x]
			p.r = rune(b)
			p.mc = false
			c.style(p, st)
		}
		x++
	}
	return x
}

func (c *Canvas) putComposed(x, y int, composed string, st Style, lim int) int {
	row, rowOff := c.rowSlice(y)
	var prev *cell
	prevIdx := -1
	for i := 0; i < len(composed); {
		r, size := utf8.DecodeRuneInString(composed[i:])
		i += size
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			continue
		}
		if r >= firstMarkOrFormat && unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
			// Batch contiguous uncomposed marks as one zero-alloc slice.
			start := i - size
			for i < len(composed) {
				nr, nsize := utf8.DecodeRuneInString(composed[i:])
				if nr < firstMarkOrFormat || !unicode.In(nr, unicode.Mn, unicode.Me, unicode.Cf) {
					break
				}
				i += nsize
			}
			c.attachMark(prev, prevIdx, composed[start:i])
			continue
		}
		w := 1
		if r >= utf8.RuneSelf {
			w = termwidth.RuneColumns(r)
		}
		if x+w > lim {
			break
		}
		prev, prevIdx = c.writeRune(row, rowOff, x, r, w, st)
		x += w
	}
	return x
}

func (c *Canvas) attachMark(prev *cell, prevIdx int, mark string) {
	if prev == nil {
		return
	}
	if c.comb == nil {
		c.comb = make(map[int]string)
	}
	if prev.mc {
		c.comb[prevIdx] += mark
		return
	}
	c.comb[prevIdx] = mark
	prev.mc = true
}

func (c *Canvas) writeRune(row []cell, rowOff, x int, r rune, w int, st Style) (*cell, int) {
	if row == nil {
		return nil, -1
	}
	if x >= 0 {
		unpairRow(row, x)
	}
	if w == 2 && x+1 >= 0 && x+1 < c.W {
		unpairRow(row, x+1)
	}
	var prev *cell
	prevIdx := -1
	if x >= 0 {
		prev = &row[x]
		prevIdx = rowOff + x
		prev.r = r
		prev.mc = false
		c.style(prev, st)
	}
	if w == 2 && x+1 >= 0 && x+1 < c.W {
		p := &row[x+1]
		p.r = 0
		p.mc = false
		c.style(p, st)
	}
	return prev, prevIdx
}

func (c *Canvas) putEllipsis(x, y int, st Style, lim int) int {
	if x+1 > lim {
		return x
	}
	if row, _ := c.rowSlice(y); row != nil && x >= 0 {
		unpairRow(row, x)
		p := &row[x]
		p.r = '…'
		p.mc = false
		c.style(p, st)
	}
	return x + 1
}

// measureAndCut walks composed text once to report whether it fits in avail
// columns and, if not, the byte offset where termwidth.Cut(s, avail-1) stops.
func measureAndCut(composed string, avail int) (fits bool, cutAt int) {
	cols := 0
	cutAt = len(composed)
	cutSet := false
	for i, r := range composed {
		w := termwidth.RuneColumns(r)
		if !cutSet && cols+w > avail-1 {
			cutAt = i
			cutSet = true
		}
		cols += w
		if cols > avail {
			return false, cutAt
		}
	}
	return true, len(composed)
}

// PutClip is Put that ends in "…" when s does not fit before end.
func (c *Canvas) PutClip(x, y int, s string, st Style, end int) int {
	avail := end - x
	lim := min(end, c.W)
	if isASCII(s) {
		if len(s) <= avail {
			return c.putASCII(x, y, s, st, lim)
		}
		if avail < 1 {
			return x
		}
		// No space before the ellipsis: "Fixed by …" reads as a gap, not a cut.
		x = c.putASCII(x, y, strings.TrimRight(s[:avail-1], " "), st, lim)
		return c.putEllipsis(x, y, st, lim)
	}
	composed := nfcfold.Compose(s)
	fits, cutAt := measureAndCut(composed, avail)
	if fits {
		return c.putComposed(x, y, composed, st, lim)
	}
	if avail < 1 {
		return x
	}
	x = c.putComposed(x, y, strings.TrimRight(composed[:cutAt], " "), st, lim)
	return c.putEllipsis(x, y, st, lim)
}

func (c *Canvas) style(p *cell, st Style) {
	if st.FG != 0 {
		p.fg = st.FG
	}
	if st.BG != 0 {
		p.bg = st.BG
	}
	p.b, p.it, p.rv = st.Bold, st.Italic, st.Reverse
}

// Recolor sets every cell in the rectangle to one foreground and background,
// keeping the text: what a modal does to the screen behind it.
func (c *Canvas) Recolor(x, y, w, h int, fg, bg Color) {
	if w <= 0 || h <= 0 {
		return
	}
	x0, x1 := max(x, 0), min(x+w, c.W)
	y0, y1 := max(y, 0), min(y+h, c.H)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	for yy := y0; yy < y1; yy++ {
		row := c.cells[yy*c.W+x0 : yy*c.W+x1]
		for i := range row {
			p := &row[i]
			p.fg, p.bg, p.b, p.it, p.rv = fg, bg, false, false, false
		}
	}
}

// Text returns the plain text of a row, for tests.
func (c *Canvas) Text(y int) string {
	rowOff := y * c.W
	row := c.cells[rowOff : rowOff+c.W]
	var b strings.Builder
	b.Grow(c.W)
	for x := range row {
		p := &row[x]
		if p.r == 0 {
			continue
		}
		b.WriteRune(p.r)
		if p.mc {
			b.WriteString(c.comb[rowOff+x])
		}
	}
	return b.String()
}

// Lines renders the canvas as one string per row, each starting from a reset,
// so any row can be written on its own.
func (c *Canvas) Lines(m Mode) []string {
	bp, ok := lineBufPool.Get().(*[]byte)
	if !ok {
		b := make([]byte, 0, c.H*(c.W+16))
		bp = &b
	}
	buf := (*bp)[:0]

	var stackEnds [64]int
	ends := stackEnds[:0]
	if c.H > len(stackEnds) {
		ends = make([]int, 0, c.H)
	}

	for y := range c.H {
		rowOff := y * c.W
		buf = c.appendRow(buf, c.cells[rowOff:rowOff+c.W], rowOff, m)
		ends = append(ends, len(buf))
	}

	all := string(buf)
	if cap(buf) <= maxPooledLineBuf {
		*bp = buf[:0]
		lineBufPool.Put(bp)
	}

	out := make([]string, c.H)
	start := 0
	for y, end := range ends {
		out[y] = all[start:end]
		start = end
	}
	return out
}

func (c *Canvas) appendRow(buf []byte, row []cell, rowOff int, m Mode) []byte {
	var (
		lastFG, lastBG        Color
		lastB, lastIt, lastRv bool
		hasLast               bool
	)
	for x := range row {
		p := &row[x]
		if p.r == 0 {
			continue
		}
		if !hasLast || p.fg != lastFG || p.bg != lastBG || p.b != lastB || p.it != lastIt || p.rv != lastRv {
			buf = append(buf, "\x1b[0"...)
			if p.b {
				buf = append(buf, ";1"...)
			}
			if p.it && m != ModeMono {
				buf = append(buf, ";3"...)
			}
			if p.rv {
				buf = append(buf, ";7"...)
			}
			buf = appendSGRColor(buf, p.fg, false, m)
			buf = appendSGRColor(buf, p.bg, true, m)
			buf = append(buf, 'm')
			lastFG, lastBG = p.fg, p.bg
			lastB, lastIt, lastRv = p.b, p.it, p.rv
			hasLast = true
		}
		if p.r >= 0 && p.r < utf8.RuneSelf {
			buf = append(buf, byte(p.r))
		} else {
			buf = utf8.AppendRune(buf, p.r)
		}
		if p.mc {
			buf = append(buf, c.comb[rowOff+x]...)
		}
	}
	return append(buf, "\x1b[0m"...)
}
