package tui

import (
	"testing"
)

const (
	benchW = 160
	benchH = 50
)

var benchLinesSink []string

type benchPalette struct {
	base   Color
	mantle Color
	surf   Color
	surf2  Color
	text   Color
	sub    Color
	muted  Color
	acc    Color
	grn    Color
	peach  Color
	yel    Color
}

func defaultBenchPalette() benchPalette {
	return benchPalette{
		base:   Hex("#1e1e2e"),
		mantle: Hex("#181825"),
		surf:   Hex("#313244"),
		surf2:  Hex("#45475a"),
		text:   Hex("#cdd6f4"),
		sub:    Hex("#a6adc8"),
		muted:  Hex("#6c7086"),
		acc:    Hex("#89b4fa"),
		grn:    Hex("#a6e3a1"),
		peach:  Hex("#fab387"),
		yel:    Hex("#f9e2af"),
	}
}

// ansi16BenchPalette pins every palette entry to the standard 16-colour xterm
// range (0-15) via With256, exercising the fallback-index path under Mode256.
func ansi16BenchPalette() benchPalette {
	p := defaultBenchPalette()
	p.base = p.base.With256(0)
	p.mantle = p.mantle.With256(8)
	p.surf = p.surf.With256(8)
	p.surf2 = p.surf2.With256(7)
	p.text = p.text.With256(15)
	p.sub = p.sub.With256(7)
	p.muted = p.muted.With256(8)
	p.acc = p.acc.With256(12)
	p.grn = p.grn.With256(10)
	p.peach = p.peach.With256(11)
	p.yel = p.yel.With256(3)
	return p
}

func drawASCIIListFrame(c *Canvas, pal benchPalette, selected int) {
	c.Fill(0, 0, benchW, benchH, pal.base)

	// Top bar.
	c.Fill(0, 0, benchW, 1, pal.mantle)
	x := c.Put(1, 0, "* deja", Style{FG: pal.acc, BG: pal.mantle, Bold: true}, benchW)
	x = c.Put(x+3, 0, " This project ", Style{FG: pal.mantle, BG: pal.acc, Bold: true}, benchW)
	c.Put(x+1, 0, " All projects ", Style{FG: pal.sub, BG: pal.mantle}, benchW)
	c.Put(benchW-24, 0, "482 sessions indexed", Style{FG: pal.muted, BG: pal.mantle}, benchW)

	// Search bar.
	c.Fill(1, 2, benchW-2, 1, pal.surf)
	sx := c.Put(2, 2, "> ", Style{FG: pal.acc, BG: pal.surf, Bold: true}, benchW-1)
	c.Put(sx, 2, "canvas render allocations", Style{FG: pal.text, BG: pal.surf, Bold: true}, benchW-1)

	const (
		listX = 1
		listW = 74
		prevX = 77
		prevW = benchW - prevX - 1
	)

	// Left list rows with highlight spans; right preview pane.
	for row := 4; row < benchH-1; row++ {
		bg := pal.base
		if row == selected {
			bg = pal.surf2
			c.Fill(listX, row, listW, 1, bg)
		}
		cx := c.Put(listX+1, row, "o ", Style{FG: pal.grn, BG: bg}, listX+listW)
		cx = c.Put(cx, row, "fix ", Style{FG: pal.text, BG: bg}, listX+listW)
		cx = c.Put(cx, row, "canvas", Style{FG: pal.mantle, BG: pal.yel, Bold: true}, listX+listW)
		cx = c.Put(cx, row, " frame ", Style{FG: pal.text, BG: bg}, listX+listW)
		cx = c.Put(cx, row, "allocations", Style{FG: pal.acc, BG: bg, Bold: true}, listX+listW)
		c.PutClip(cx, row, " in internal/tui/canvas.go during 160x50 redraws", Style{FG: pal.sub, BG: bg}, listX+listW-8)
		c.Put(listX+listW-7, row, "  12m", Style{FG: pal.muted, BG: bg}, listX+listW)

		// Preview pane on the right.
		pbg := pal.base
		if row%4 == 0 {
			pbg = pal.surf
			c.Fill(prevX, row, prevW, 1, pbg)
		}
		px := c.Put(prevX+1, row, "preview: ", Style{FG: pal.peach, BG: pbg, Bold: row%4 == 0}, prevX+prevW)
		px = c.Put(px, row, "highlighted ", Style{FG: pal.acc, BG: pbg, Italic: true}, prevX+prevW)
		c.PutClip(px, row, "benchmark run covering ASCII list rows and match spans across the viewport", Style{FG: pal.text, BG: pbg}, prevX+prevW-1)
	}

	// Footer.
	c.Fill(0, benchH-1, benchW, 1, pal.mantle)
	c.Put(1, benchH-1, "enter open  / search  tab scope  ? keys  q quit", Style{FG: pal.muted, BG: pal.mantle}, benchW)
}

func BenchmarkCanvasASCIIList(b *testing.B) {
	cases := []struct {
		name string
		mode Mode
		pal  benchPalette
	}{
		{"TrueColor", ModeTrue, defaultBenchPalette()},
		{"ANSI256", Mode256, defaultBenchPalette()},
		{"ANSI16", Mode256, ansi16BenchPalette()},
		{"NoColor", ModeMono, defaultBenchPalette()},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			c := NewCanvas(benchW, benchH)
			b.ReportAllocs()
			for b.Loop() {
				drawASCIIListFrame(c, tc.pal, 10)
				benchLinesSink = c.Lines(tc.mode)
			}
		})
	}
}

func BenchmarkCanvasCJKAndCombining(b *testing.B) {
	pal := defaultBenchPalette()

	b.Run("MixedCJKUnpair", func(b *testing.B) {
		c := NewCanvas(benchW, benchH)
		rows := []string{
			"消费者重平衡修复 · 日本語端末幅テスト · 한국어 세션 검색 · fix race in consumer group rebalance handler",
			"终端画布双宽字符截断与边界对齐 · ワイド文字のクリップ処理 · 유니코드 넓이 계산 및 프레임 렌더링 최적화",
			"构建索引管道并发控制 · 非同期ジョブのバックプレッシャ制御 · 워크스페이스 경로 정규화 및 캐시 무효화",
			"渲染性能基准测试 160x50 · 全角記号「」【】とASCII混在行 · 혼합 텍스트 클리핑 및 경계 덮어쓰기 검증",
		}
		b.ReportAllocs()
		for b.Loop() {
			c.Fill(0, 0, benchW, benchH, pal.base)
			for y := range benchH {
				line := rows[y%len(rows)]
				// Clip at an odd column to exercise wide-rune boundary clipping.
				c.PutClip(1, y, line, Style{FG: pal.text, BG: pal.base}, benchW-11)
				// Overwrite mid-row cells to force unpair on both left and right halves.
				c.Put(3, y, "!", Style{FG: pal.peach, BG: pal.surf, Bold: true}, benchW)
				c.Put(21, y, "中", Style{FG: pal.acc, BG: pal.surf2}, benchW)
				c.Fill(55, y, 5, 1, pal.mantle)
				c.Put(benchW-10, y, " 12ms", Style{FG: pal.muted, BG: pal.base}, benchW)
			}
			benchLinesSink = c.Lines(ModeTrue)
		}
	})

	b.Run("CombiningText", func(b *testing.B) {
		c := NewCanvas(benchW, benchH)
		// Mix of NFD composable marks (e+0301, u+0308), non-composing marks
		// (x+0301+0323, か+3099), and format/joiner runes (U+200D).
		rows := []string{
			"cafe\u0301 u\u0308ber-server re\u0301sume\u0301 nai\u0308ve x\u0301\u0323 か\u3099 a\u200db path/to/u\u0308ber-module/canvas.go",
			"A\u030angstro\u0308m co\u0308operate facade\u0327 z\u0304\u0307 が\u309a 消费者重平衡 · e\u0301tude de cas sur le rendu terminal",
		}
		b.ReportAllocs()
		for b.Loop() {
			c.Fill(0, 0, benchW, benchH, pal.base)
			for y := range benchH {
				line := rows[y%len(rows)]
				c.PutClip(0, y, line, Style{FG: pal.text, BG: pal.base}, benchW)
			}
			benchLinesSink = c.Lines(ModeTrue)
		}
	})
}

func BenchmarkCanvasSparseRedraw(b *testing.B) {
	pal := defaultBenchPalette()
	c := NewCanvas(benchW, benchH)
	drawASCIIListFrame(c, pal, 10)

	const (
		listX = 1
		listW = 74
	)
	prevSel := 10
	nextSel := 11

	b.ReportAllocs()
	for b.Loop() {
		// Unhighlight previous row and highlight next row, plus status tick.
		c.Fill(listX, prevSel, listW, 1, pal.base)
		cx := c.Put(listX+1, prevSel, "o ", Style{FG: pal.grn, BG: pal.base}, listX+listW)
		cx = c.Put(cx, prevSel, "fix ", Style{FG: pal.text, BG: pal.base}, listX+listW)
		cx = c.Put(cx, prevSel, "canvas", Style{FG: pal.mantle, BG: pal.yel, Bold: true}, listX+listW)
		c.PutClip(cx, prevSel, " frame allocations in internal/tui/canvas.go", Style{FG: pal.sub, BG: pal.base}, listX+listW-8)

		c.Fill(listX, nextSel, listW, 1, pal.surf2)
		cx = c.Put(listX+1, nextSel, "o ", Style{FG: pal.grn, BG: pal.surf2}, listX+listW)
		cx = c.Put(cx, nextSel, "fix ", Style{FG: pal.text, BG: pal.surf2}, listX+listW)
		cx = c.Put(cx, nextSel, "canvas", Style{FG: pal.mantle, BG: pal.yel, Bold: true}, listX+listW)
		c.PutClip(cx, nextSel, " frame allocations in internal/tui/canvas.go", Style{FG: pal.sub, BG: pal.surf2}, listX+listW-8)

		c.Put(benchW-2, 0, "|", Style{FG: pal.acc, BG: pal.mantle}, benchW)

		benchLinesSink = c.Lines(ModeTrue)

		prevSel, nextSel = nextSel, prevSel
	}
}

func BenchmarkCanvasDenseReader(b *testing.B) {
	pal := defaultBenchPalette()
	prose := []string{
		"The terminal renderer compares each serialized row string with the previous frame and writes only the changed rows inside a synchronized update block.",
		"When a session transcript contains mixed CJK wide runes, code fences, and highlighted search terms, every redraw fills the canvas and emits ANSI escapes.",
		"    for x := range c.W { p := &c.cells[y*c.W+x]; if p.r == 0 { continue }; emit(p) } // hot path over 8000 cells per 160x50 frame",
		"Recoloring the backdrop behind a modal drops bold, italic, and reverse attributes while keeping every rune intact across the entire viewport.",
	}

	b.ReportAllocs()
	for b.Loop() {
		c := NewCanvas(benchW, benchH)
		c.Fill(0, 0, benchW, benchH, pal.base)
		c.Fill(0, 0, benchW, 1, pal.mantle)
		c.Put(1, 0, "Reader · session-6486 · internal/tui", Style{FG: pal.text, BG: pal.mantle, Bold: true}, benchW)

		for y := 2; y < benchH-1; y++ {
			line := prose[y%len(prose)]
			isCode := y%4 == 2
			bg := pal.base
			st := Style{FG: pal.text, BG: bg}
			if isCode {
				bg = pal.surf
				c.Fill(4, y, benchW-8, 1, bg)
				st = Style{FG: pal.sub, BG: bg}
			}
			// Draw wrapped body with two inline highlight spans.
			x := c.Put(6, y, line[:28], st, benchW-6)
			x = c.Put(x, y, line[28:38], Style{FG: pal.mantle, BG: pal.yel, Bold: true}, benchW-6)
			x = c.Put(x, y, line[38:76], st, benchW-6)
			x = c.Put(x, y, line[76:86], Style{FG: pal.acc, BG: bg, Bold: true, Italic: true}, benchW-6)
			c.PutClip(x, y, line[86:], st, benchW-6)
		}

		// Simulate dimming a modal backdrop band with Recolor.
		c.Recolor(0, 0, benchW, 8, pal.muted, pal.mantle)
		benchLinesSink = c.Lines(ModeTrue)
	}
}

func BenchmarkCanvasMultiStyle(b *testing.B) {
	styles := []Style{
		{FG: Hex("#f38ba8"), BG: Hex("#1e1e2e"), Bold: true},
		{FG: Hex("#a6e3a1"), BG: Hex("#313244"), Italic: true},
		{FG: Hex("#89b4fa"), BG: Hex("#181825"), Reverse: true},
		{FG: Hex("#fab387"), BG: Hex("#45475a"), Bold: true, Italic: true},
		{FG: Hex("#f9e2af"), BG: Hex("#11111b")},
		{FG: Hex("#cba6f7"), BG: Hex("#1e1e2e"), Bold: true, Reverse: true},
		{FG: Hex("#94e2d5"), BG: Hex("#313244")},
		{FG: Hex("#cdd6f4"), BG: Hex("#181825"), Italic: true, Reverse: true},
	}

	c := NewCanvas(benchW, benchH)
	for y := range benchH {
		for x := 0; x < benchW; x += 4 {
			st := styles[(x/4+y)%len(styles)]
			c.Put(x, y, "abcd", st, benchW)
		}
	}

	for _, tc := range []struct {
		name string
		mode Mode
	}{
		{"TrueColor", ModeTrue},
		{"ANSI256", Mode256},
		{"NoColor", ModeMono},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				benchLinesSink = c.Lines(tc.mode)
			}
		})
	}
}
