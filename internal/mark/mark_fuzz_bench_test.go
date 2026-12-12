package mark

import (
	"fmt"
	"strings"
	"testing"
)

func TestCellsPath(t *testing.T) {
	square := []Cell{{Row: 0, Col: 0}, {Row: 0, Col: 1}, {Row: 1, Col: 0}, {Row: 1, Col: 1}}
	messy := []Cell{square[3], square[1], square[0], square[2], square[1]}
	const want = "M0 0h20v20h-20Z"

	for _, in := range [][]Cell{square, messy} {
		if got := cellsPath(in, 0, 0, 10); got != want {
			t.Errorf("cellsPath(%v) = %q, want %q", in, got, want)
		}
	}
	for _, size := range []int{0, -1} {
		if got := cellsPath(square, 0, 0, size); got != "" {
			t.Errorf("size %d: got %q, want empty", size, got)
		}
	}
}

func FuzzMarkCellsPath(f *testing.F) {
	f.Add([]byte{0, 1, 0, 1, 0, 2})
	f.Fuzz(func(t *testing.T, data []byte) {
		var cells []Cell
		want := map[[2]int]bool{}
		for i := 0; i+1 < len(data); i += 2 {
			r, c := int(data[i]%16), int(data[i+1]%16)
			cells = append(cells, Cell{Row: r, Col: c})
			want[[2]int{r, c}] = true
		}

		got := map[[2]int]bool{}
		for _, rect := range strings.SplitAfter(cellsPath(cells, 0, 0, 1), "Z") {
			if rect == "" {
				continue
			}
			var x, y, w, h, back int
			if _, err := fmt.Sscanf(rect, "M%d %dh%dv%dh-%dZ", &x, &y, &w, &h, &back); err != nil {
				t.Fatalf("bad rect %q: %v", rect, err)
			}
			for r := y; r < y+h; r++ {
				for c := x; c < x+w; c++ {
					p := [2]int{r, c}
					if got[p] || !want[p] {
						t.Fatalf("overlap or extra cell %v", p)
					}
					got[p] = true
				}
			}
		}
		if len(got) != len(want) {
			t.Fatalf("covered %d cells, want %d", len(got), len(want))
		}
	})
}

func BenchmarkCellsPath(b *testing.B) {
	var cells []Cell
	for r := range 16 {
		for c := range 16 {
			if (r/2+c/3)%2 == 0 {
				cells = append(cells, Cell{Row: r, Col: c})
			}
		}
	}
	b.ReportAllocs()
	for range b.N {
		cellsPath(cells, 0, 0, 10)
	}
}

func TestGridOutOfRange(t *testing.T) {
	m := Mood{}
	origEars, origTails, origEyes := Ears[m.EarSet], Tails[m.TailSet], Eyes[m.EyeSet]
	t.Cleanup(func() {
		Ears[m.EarSet], Tails[m.TailSet], Eyes[m.EyeSet] = origEars, origTails, origEyes
	})
	ears := make([]string, len(Body)+3)
	for i := range ears {
		ears[i] = "ab"
	}
	Ears[m.EarSet] = ears
	bad := []Cell{
		{Row: -1, Col: 0},
		{Row: 0, Col: -1},
		{Row: len(Body), Col: 0},
		{Row: 0, Col: 1 << 20},
		{Row: 1 << 20, Col: 1 << 20},
	}
	Tails[m.TailSet] = bad
	Eyes[m.EyeSet] = bad
	g := Grid(m)
	if len(g) != len(Body) {
		t.Errorf("len(Grid) = %d, want %d", len(g), len(Body))
	}
}
