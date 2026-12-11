package tui

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/termwidth"
)

func TestPutClipsAndKeepsTheSurface(t *testing.T) {
	c := NewCanvas(10, 2)
	surf := Hex("#26263a")
	c.Fill(0, 0, 10, 1, surf)
	if x := c.Put(2, 0, "hello world", Style{FG: Hex("#ffffff")}, 8); x != 8 {
		t.Errorf("Put stops at max, got x=%d", x)
	}
	if got := c.Text(0); got != "  hello   " {
		t.Errorf("row = %q", got)
	}
	if c.cells[3].bg != surf {
		t.Error("text written with no background must keep the surface under it")
	}
	if x := c.Put(0, 5, "off the canvas", Style{}, 10); x != 10 {
		t.Errorf("a row below the canvas still advances, got %d", x)
	}
}

func TestPutWideAndCombining(t *testing.T) {
	c := NewCanvas(6, 1)
	x := c.Put(0, 0, "日本x", Style{}, 6)
	if x != 5 || c.Text(0) != "日本x " {
		t.Errorf("wide runes take two cells: x=%d row=%q", x, c.Text(0))
	}
	c = NewCanvas(4, 1)
	if x := c.Put(0, 0, "日本", Style{}, 3); x != 2 || c.Text(0) != "日  " {
		t.Errorf("a wide rune that does not fit is left out: x=%d %q", x, c.Text(0))
	}
	c = NewCanvas(4, 1)
	c.Put(0, 0, "éx", Style{}, 4)
	if got := c.Text(0); got != "éx  " {
		t.Errorf("a combining mark is composed or rides on its letter, got %q", got)
	}
	c = NewCanvas(4, 1)
	c.Put(0, 0, string(rune(0x301))+"a\x01", Style{}, 4)
	if got := c.Text(0); got != "a   " {
		t.Errorf("a leading mark and control bytes draw nothing, got %q", got)
	}
	// Writing over half of a wide rune blanks the other half, so the row
	// keeps the screen's width.
	for _, c := range []struct {
		put  func(c *Canvas)
		want string
	}{
		{func(c *Canvas) { c.Put(1, 0, "a", Style{}, 6) }, " ax   "},
		{func(c *Canvas) { c.Put(0, 0, "a", Style{}, 6) }, "a x   "},
		{func(c *Canvas) { c.Put(1, 0, "本", Style{}, 6) }, " 本   "},
		{func(c *Canvas) { c.Fill(1, 0, 2, 1, 0) }, "      "},
	} {
		cv := NewCanvas(6, 1)
		cv.Put(0, 0, "日x", Style{}, 6)
		c.put(cv)
		if got := cv.Text(0); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
		if w := termwidth.Columns(cv.Text(0)); w != 6 {
			t.Errorf("%q is %d columns wide", cv.Text(0), w)
		}
	}
}

func TestPutClip(t *testing.T) {
	c := NewCanvas(8, 1)
	c.PutClip(0, 0, "abcdefghij", Style{}, 6)
	if got := c.Text(0); got != "abcde…  " {
		t.Errorf("clipped = %q", got)
	}
	c = NewCanvas(8, 1)
	c.PutClip(0, 0, "abc", Style{}, 6)
	if got := c.Text(0); got != "abc     " {
		t.Errorf("fits = %q", got)
	}
	// A cut that lands after a space does not leave it before the ellipsis.
	c = NewCanvas(8, 1)
	c.PutClip(0, 0, "ab cdefgh", Style{}, 4)
	if got := c.Text(0); got != "ab…     " {
		t.Errorf("cut at a space = %q", got)
	}
	if x := c.PutClip(6, 0, "abc", Style{}, 6); x != 6 {
		t.Errorf("no room writes nothing, got %d", x)
	}
}

func TestRecolorAndLines(t *testing.T) {
	c := NewCanvas(3, 1)
	c.Put(0, 0, "ab", Style{FG: Hex("#ff0000"), BG: Hex("#000000"), Bold: true, Italic: true, Reverse: true}, 3)
	truecolor := c.Lines(ModeTrue)[0]
	if !strings.Contains(truecolor, "38;2;255;0;0") || !strings.Contains(truecolor, ";1;3;7") {
		t.Errorf("truecolor line = %q", truecolor)
	}
	if l := c.Lines(Mode256)[0]; !strings.Contains(l, "38;5;196") {
		t.Errorf("256 line = %q", l)
	}
	mono := c.Lines(ModeMono)[0]
	if strings.Contains(mono, "38;") || strings.Contains(mono, ";3") || !strings.Contains(mono, ";7") {
		t.Errorf("mono keeps reverse and bold only: %q", mono)
	}
	c.Recolor(0, 0, 3, 1, Hex("#585b70"), Hex("#181825"))
	if p := c.cells[0]; p.b || p.rv || p.fg != Hex("#585b70") {
		t.Errorf("recolor drops the style: %+v", p)
	}
	if NewCanvas(0, 0).W != 1 {
		t.Error("a zero canvas is one cell")
	}
}

func TestColors(t *testing.T) {
	if Hex("#zzzzzz") != 0 || Hex("#123") != 0 {
		t.Error("a malformed colour is no colour")
	}
	for in, want := range map[string]int{"#ff0000": 196, "#000000": 16, "#ffffff": 231, "#808080": 244, "#1e1e2e": 235, "#111111": 233} {
		if got := to256(Hex(in)); got != want {
			t.Errorf("to256(%s) = %d, want %d", in, got, want)
		}
	}
	if Index256(208) != Hex("#ff8700") || Index256(240) != Hex("#585858") || Index256(3) != Hex("#bcbcbc") {
		t.Error("Index256 round trip")
	}
	pinned := Hex("#dce0e8").With256(253)
	if to256(Hex("#dce0e8")) != 254 || to256(pinned) != 253 || pinned.With256(252).With256(-1) != Hex("#dce0e8").With256(252) {
		t.Errorf("With256: rounds to %d, pinned to %d", to256(Hex("#dce0e8")), to256(pinned))
	}
	if r, g, b := pinned.rgb(); r != 0xdc || g != 0xe0 || b != 0xe8 || Color(0).With256(3) != 0 {
		t.Error("With256 keeps the truecolor value and leaves no colour as none")
	}
	for _, c := range []struct {
		env  map[string]string
		want Mode
	}{
		{map[string]string{"NO_COLOR": "1", "COLORTERM": "truecolor"}, ModeMono},
		{map[string]string{"COLORTERM": "24bit"}, ModeTrue},
		{map[string]string{"WT_SESSION": "x"}, ModeTrue},
		{map[string]string{"TERM_PROGRAM": "iTerm.app"}, ModeTrue},
		{map[string]string{}, Mode256},
	} {
		for _, k := range []string{"NO_COLOR", "COLORTERM", "WT_SESSION", "TERM_PROGRAM"} {
			t.Setenv(k, c.env[k])
		}
		if got := DetectMode(); got != c.want {
			t.Errorf("DetectMode(%v) = %v, want %v", c.env, got, c.want)
		}
	}
}

// Draw writes only the rows that changed since the last frame.
func TestDrawWritesOnlyChangedRows(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	term := &Term{out: f, Mode: ModeMono}
	c := NewCanvas(4, 3)
	c.Put(0, 0, "top", Style{}, 4)
	c.Put(0, 2, "end", Style{}, 4)
	term.Draw(c)
	c.Put(0, 2, "END", Style{}, 4)
	off, _ := f.Seek(0, 1)
	term.Draw(c)
	b, _ := os.ReadFile(f.Name())
	second := string(b[off:])
	if strings.Contains(second, "top") || !strings.Contains(second, "\x1b[3;1H") || !strings.Contains(second, "END") {
		t.Errorf("second frame = %q", second)
	}
	term.Invalidate()
	off, _ = f.Seek(0, 1)
	term.Draw(c)
	term.Write("x")
	b, _ = os.ReadFile(f.Name())
	if !strings.Contains(string(b[off:]), "top") {
		t.Error("after Invalidate every row is written")
	}
}

// referenceLines mirrors the naive per-row ANSI serializer so tests can assert
// byte-for-byte output equivalence against Canvas.Lines across every mode.
func referenceLines(c *Canvas, m Mode) []string {
	out := make([]string, c.H)
	for y := range c.H {
		var b strings.Builder
		var last *cell
		for x := range c.W {
			p := &c.cells[y*c.W+x]
			if p.r == 0 {
				continue
			}
			if last == nil || p.fg != last.fg || p.bg != last.bg || p.b != last.b || p.it != last.it || p.rv != last.rv {
				b.WriteString("\x1b[0")
				if p.b {
					b.WriteString(";1")
				}
				if p.it && m != ModeMono {
					b.WriteString(";3")
				}
				if p.rv {
					b.WriteString(";7")
				}
				for _, col := range []struct {
					v  Color
					bg bool
				}{{p.fg, false}, {p.bg, true}} {
					if col.v == 0 || m == ModeMono {
						continue
					}
					base := "38"
					if col.bg {
						base = "48"
					}
					if m == ModeTrue {
						r, g, bl := col.v.rgb()
						b.WriteString(";" + base + ";2;" + strconv.Itoa(r) + ";" + strconv.Itoa(g) + ";" + strconv.Itoa(bl))
					} else {
						b.WriteString(";" + base + ";5;" + strconv.Itoa(to256(col.v)))
					}
				}
				b.WriteString("m")
				last = p
			}
			b.WriteRune(p.r)
			if p.mc {
				b.WriteString(c.comb[y*c.W+x])
			}
		}
		b.WriteString("\x1b[0m")
		out[y] = b.String()
	}
	return out
}

func TestCanvasLinesByteExactAndConcurrent(t *testing.T) {
	pal := defaultBenchPalette()
	c := NewCanvas(40, 70) // H > 64 exercises heap-allocated row offsets
	c.Fill(0, 0, 40, 70, pal.base)
	// Exercise no-op bounds in Fill and Recolor.
	c.Fill(0, 0, 0, 1, pal.surf)
	c.Fill(50, 0, 4, 1, pal.surf)
	c.Recolor(0, 0, 0, 1, pal.text, pal.base)
	c.Recolor(50, 0, 4, 1, pal.text, pal.base)

	c.Put(0, 0, "ASCII\t\x7fspan", Style{FG: pal.acc, BG: pal.surf, Bold: true}, 40)
	c.Put(0, 1, "消费者重平衡 · 日本語 · 한국어", Style{FG: pal.grn, BG: pal.mantle, Italic: true}, 40)
	c.Put(3, 1, "!", Style{FG: pal.peach, Reverse: true}, 40)
	// Consecutive combining marks + combining marks split by a control rune.
	c.Put(0, 2, "x\u0301\u0323 q\u0301\x01\u0323 \u3042\u3099 か\u3099 cafe\u0301", Style{FG: pal.text.With256(12), BG: pal.base.With256(0)}, 40)
	if got := c.Text(2); !strings.HasPrefix(got, "x\u0301\u0323 q\u0301\u0323 \u3042\u3099 \u304c café") {
		t.Fatalf("combining row = %q", got)
	}
	// Overwriting a cell with combining marks clears the old marks.
	c.Put(0, 2, "Z", Style{FG: pal.yel, Bold: true}, 40)
	if !strings.HasPrefix(c.Text(2), "Z q\u0301\u0323") {
		t.Fatalf("overwritten combining cell leaked marks: %q", c.Text(2))
	}
	// Negative x and end > W clamping.
	c.Put(-1, 3, "日本a", Style{FG: pal.text}, 100)
	if got := c.Text(3); !strings.HasPrefix(got, "本a") {
		t.Fatalf("negative-x wide rune = %q", got)
	}
	c.Recolor(0, 1, 10, 2, pal.muted, pal.mantle)

	modes := []Mode{ModeTrue, Mode256, ModeMono}
	want := make(map[Mode][]string, len(modes))
	for _, m := range modes {
		want[m] = referenceLines(c, m)
	}

	var wg sync.WaitGroup
	for _, m := range modes {
		wg.Add(1)
		go func(mode Mode) {
			defer wg.Done()
			for range 4 {
				got := c.Lines(mode)
				if !slices.Equal(got, want[mode]) {
					t.Errorf("Lines(%v) mismatch", mode)
				}
			}
		}(m)
	}
	wg.Wait()
}

func TestPutClipUnicodeAndEdges(t *testing.T) {
	cases := []struct {
		name  string
		w     int
		x     int
		end   int
		in    string
		want  string
		wantX int
	}{
		{"cjk fits", 8, 0, 6, "日本x", "日本x   ", 5},
		{"cjk clipped odd", 8, 0, 5, "消费者重平衡", "消费…   ", 5},
		{"cjk clipped even", 8, 0, 6, "消费者重平衡", "消费…   ", 5},
		{"cjk clipped trims space", 8, 0, 4, "日 本重平衡", "日…     ", 3},
		{"cjk avail zero", 8, 6, 6, "日本", "        ", 6},
		{"decomposed fits", 8, 0, 5, "cafe\u0301", "café    ", 4},
		{"decomposed clipped", 8, 0, 4, "cafe\u0301 au lait", "caf…    ", 4},
		{"ellipsis clamped to canvas", 4, 0, 10, "abcdefghijk", "abcd", 4},
		{"ascii clipped off-canvas end", 4, 4, 6, "abcdef", "    ", 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewCanvas(tc.w, 1)
			gotX := c.PutClip(tc.x, 0, tc.in, Style{}, tc.end)
			if gotX != tc.wantX || c.Text(0) != tc.want {
				t.Errorf("PutClip(%q) = x:%d text:%q, want x:%d text:%q", tc.in, gotX, c.Text(0), tc.wantX, tc.want)
			}
		})
	}
}

func TestColorHelpersExact(t *testing.T) {
	// Verify nearCubeLevel matches brute-force minimum squared distance for 0..255.
	for v := range 256 {
		best, bi := 1<<30, 0
		for i, l := range cubeLevels {
			if d := (v - l) * (v - l); d < best {
				best, bi = d, i
			}
		}
		if got := nearCubeLevel(v); got != bi {
			t.Fatalf("nearCubeLevel(%d) = %d, want %d", v, got, bi)
		}
	}
	if To256(Hex("#ff0000")) != 196 {
		t.Errorf("To256(#ff0000) = %d, want 196", To256(Hex("#ff0000")))
	}
	// Verify firstMarkOrFormat is the exact lowest rune in Mn, Me, or Cf.
	for r := range rune(firstMarkOrFormat) {
		if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
			t.Fatalf("rune U+%04X below firstMarkOrFormat is Mn/Me/Cf", r)
		}
	}
	if !unicode.In(firstMarkOrFormat, unicode.Mn, unicode.Me, unicode.Cf) {
		t.Fatalf("firstMarkOrFormat U+%04X is not Mn/Me/Cf", firstMarkOrFormat)
	}
}
