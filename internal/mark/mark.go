// Package mark holds the cat sprite: the one description of the animal that the
// terminal banner and the SVG assets both draw from.
//
// It lives here rather than in cmd/deja because the assets were hand-authored
// from a throwaway script, which meant a change to the sprite would not reach
// them and nothing would say so. Now both readers take the same grid.
package mark

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// The mark is a 24x22 pixel sprite. In the terminal it prints as half blocks:
// one cell carries two pixel rows, so twenty-two rows of detail cost eleven
// lines. Every feature sits on a whole pair of rows, because a feature split
// across a cell boundary makes that cell carry two colours and prints as a seam.
//
// Three colours, each one the xterm-256 palette holds exactly, so the banner and
// the SVG assets are the same colour rather than two approximations of one: 103
// for the coat, 208 for the nose, 234 for the eyes. The eyes are painted rather
// than left transparent — a hole takes the background, and on a light terminal
// that turns the eye near-white against the coat.
const (
	Coat    = 103
	Accent  = 208
	Feature = 234
)

// Hex gives each palette entry its exact sRGB value, so an SVG and a terminal
// that both honour the palette land on the same pixel.
var Hex = map[int]string{
	Coat:    "#8787af",
	Accent:  "#ff8700",
	Feature: "#1c1c1c",
}

// Body is everything that never changes: ears, head, chest, haunches, paws.
// '#' is coat, 'n' the nose, '.' is nothing; eyes and tail are laid over it.
var Body = []string{
	"....#............#......",
	"...###..........###.....",
	"...####........####.....",
	"...#####......#####.....",
	"...################.....",
	"..##################....",
	"..##################....",
	"..##################....",
	"..##################....",
	"..##################....",
	"..##################....",
	"..########nn########....",
	"..##################....",
	"...################.....",
	"....##############......",
	".....############.......",
	".....############.......",
	".....############.......",
	".....############.......",
	"....##############......",
	"....##############......",
	".....####....####.......",
}

// Cell is one pixel of the sprite, addressed row then column.
type Cell struct{ Row, Col int }

// Eyes carry the whole expression: the mark has no mouth, because at this size
// a mouth reads as a dark blob stuck to the nose rather than as a curve.
var Eyes = map[string][]Cell{
	// "none" is the face with no eyes painted at all. An animated mark needs it:
	// the still body underneath has to carry coat where the eyes will go, or
	// hiding the open-eye group leaves two holes in the head.
	"none":   nil,
	"tall":   {{7, 5}, {7, 6}, {8, 5}, {8, 6}, {9, 5}, {9, 6}, {7, 15}, {7, 16}, {8, 15}, {8, 16}, {9, 15}, {9, 16}},
	"wide":   {{6, 5}, {6, 6}, {7, 5}, {7, 6}, {8, 5}, {8, 6}, {9, 5}, {9, 6}, {6, 15}, {6, 16}, {7, 15}, {7, 16}, {8, 15}, {8, 16}, {9, 15}, {9, 16}},
	"closed": {{9, 4}, {9, 5}, {9, 6}, {9, 7}, {9, 14}, {9, 15}, {9, 16}, {9, 17}},
	// "half" is "tall" with the top row covered, which is where a lid closing
	// from above would be halfway. It is not "low": that one sits two rows
	// further down, so animating a blink through it slides the eyes down the
	// face instead of closing them.
	"half": {{8, 5}, {8, 6}, {9, 5}, {9, 6}, {8, 15}, {8, 16}, {9, 15}, {9, 16}},
	"low":  {{10, 5}, {10, 6}, {11, 5}, {11, 6}, {10, 15}, {10, 16}, {11, 15}, {11, 16}},
	"wink": {{9, 4}, {9, 5}, {9, 6}, {9, 7}, {7, 15}, {7, 16}, {8, 15}, {8, 16}, {9, 15}, {9, 16}},
}

// Ears are the other half of the expression, and the only part of the outline
// a mood is allowed to change.
var Ears = map[string][]string{
	"up": nil,
	"flat": {
		"........................",
		"........................",
		".###............###.....",
		".#####........#####.....",
	},
	"flick": {
		"....#...................",
		"...###..................",
		"...####.........###.....",
		"...#####......#####.....",
	},
}

// Tails are the tail poses. The tail hugs the body and only the tip moves. An arcing tail steps one column
// per row and those diagonals print as loose shards; a vertical shank stays
// solid and still reads as a wag, because the tip is what changes. It sits two
// columns clear of the body: one column reads as a printing fault and none fuses
// the two into a single blob.
var Tails = map[string][]Cell{
	"up":   {{20, 18}, {20, 19}, {19, 18}, {19, 19}, {18, 19}, {18, 20}, {17, 19}, {17, 20}, {16, 19}, {16, 20}, {15, 19}, {15, 20}, {14, 19}, {14, 20}},
	"mid":  {{20, 18}, {20, 19}, {19, 18}, {19, 19}, {18, 19}, {18, 20}, {17, 19}, {17, 20}, {16, 19}, {16, 20}, {15, 19}, {15, 20}, {14, 20}, {14, 21}},
	"out":  {{20, 18}, {20, 19}, {19, 18}, {19, 19}, {18, 19}, {18, 20}, {17, 19}, {17, 20}, {16, 19}, {16, 20}, {15, 20}, {15, 21}, {14, 21}, {14, 22}},
	"curl": {{20, 18}, {20, 19}, {21, 19}, {21, 20}, {21, 21}, {20, 21}, {20, 22}},
	"down": {{20, 18}, {20, 19}, {21, 19}, {21, 20}, {21, 21}},
}

// Paws are the two front paws, the bottom row of the sprite. They are named
// separately so an animation can move them apart from the body: a cat tucks
// them under itself in the air and spreads them on landing.
//
// Sideways is all they can do. They are one row tall and sit on the floor of the
// sprite, so lifting one by the only amount there is — a whole cell — hides it
// inside the haunches and leaves a notch where it was.
var Paws = map[string][]Cell{
	"left":  {{21, 5}, {21, 6}, {21, 7}, {21, 8}},
	"right": {{21, 13}, {21, 14}, {21, 15}, {21, 16}},
}

// WagCycle is the wag: three positions of the same cells, ping-ponged, so the
// tip travels out and comes back rather than snapping between two poses. Two
// poses alternating reads as a twitch — the middle one is what makes it a
// gesture. The body never moves, or the whole animal reads as jitter.
var WagCycle = []string{"up", "mid", "out", "mid"}

// Mood is what the cat is doing about the thing that just happened. Only the
// moments the CLI actually has are listed: the banner prints twice, and a mood
// with no moment would be decoration pretending to be a signal.
type Mood struct {
	EyeSet, EarSet, TailSet string
	CoatColour              int
}

var (
	// Ready is the pose the SVG assets are drawn in, so the banner and the
	// mark on a page are the same animal in the same position.
	Ready = Mood{EyeSet: "tall", EarSet: "up", TailSet: "up", CoatColour: Coat}
	// Surprised is the pose for something unexpected.
	Surprised = Mood{EyeSet: "wide", EarSet: "up", TailSet: "mid", CoatColour: Coat}
	// Asleep is the pose for a view with no sessions in it yet.
	Asleep = Mood{EyeSet: "closed", EarSet: "up", TailSet: "curl", CoatColour: Coat}
	// Nothing is the pose for a search that found nothing.
	Nothing = Mood{EyeSet: "low", EarSet: "flat", TailSet: "down", CoatColour: Coat}
)

// Grid lays a mood over the body and returns the finished pixel grid.
func Grid(m Mood) [][]byte {
	g := make([][]byte, len(Body))
	for i, row := range Body {
		g[i] = []byte(row)
	}
	if ears := Ears[m.EarSet]; ears != nil {
		for i, row := range ears {
			g[i] = []byte(row)
		}
	}
	for _, c := range Tails[m.TailSet] {
		if c.Row >= 0 && c.Row < len(g) && c.Col >= 0 && c.Col < len(g[c.Row]) {
			g[c.Row][c.Col] = '#'
		}
	}
	for _, c := range Eyes[m.EyeSet] {
		if c.Row >= 0 && c.Row < len(g) && c.Col >= 0 && c.Col < len(g[c.Row]) {
			g[c.Row][c.Col] = 'o'
		}
	}
	return g
}

// Path is one SVG fill: every cell of a single colour, as path data.
type Path struct {
	Fill string
	D    string
}

// run is one horizontal stretch of cells of a single colour within a row.
type run struct{ c0, c1 int }

// cellsPath writes cells as path data as few rectangles as it can: adjacent
// cells merge across a row, and a row's stretch merges downwards for as long as
// the rows below hold exactly the same one.
//
// One path per colour rather than one rect per pixel, and one rect per block
// rather than one per row, because every edge between two rectangles is a place
// the renderer can leave a hairline of background. At whole-number scale it
// never showed; the mark is animated with a scale transform now, so the sprite
// spends most of its time at a fractional size and every seam it has is visible
// as a bright line across the animal.
func cellsPath(cells []Cell, x0, y0, size int) string {
	if size <= 0 {
		return ""
	}
	sorted := slices.Clone(cells)
	slices.SortFunc(sorted, func(a, b Cell) int {
		return cmp.Or(cmp.Compare(a.Row, b.Row), cmp.Compare(a.Col, b.Col))
	})
	sorted = slices.Compact(sorted)

	type span struct {
		row, c0, c1 int
		taken       bool
	}
	spans := make([]span, 0, len(sorted))
	for i := 0; i < len(sorted); {
		j := i
		for j+1 < len(sorted) && sorted[j+1].Row == sorted[i].Row && sorted[j+1].Col == sorted[j].Col+1 {
			j++
		}
		spans = append(spans, span{row: sorted[i].Row, c0: sorted[i].Col, c1: sorted[j].Col})
		i = j + 1
	}

	var b strings.Builder
	for i, s := range spans {
		if s.taken {
			continue
		}
		h := 1
		for k := i + 1; k < len(spans) && spans[k].row <= s.row+h; k++ {
			if spans[k].row == s.row+h && spans[k].c0 == s.c0 && spans[k].c1 == s.c1 {
				spans[k].taken = true
				h++
			}
		}
		w := (s.c1 - s.c0 + 1) * size
		fmt.Fprintf(&b, "M%d %dh%dv%dh-%dZ", x0+s.c0*size, y0+s.row*size, w, h*size, w)
	}
	return b.String()
}

// order keeps the colours in a fixed sequence: coat, features, nose. A map walk
// would reorder the paths on every run and turn a no-op regeneration into a diff.
var order = []int{Coat, Feature, Accent}

// Paths draws a mood as one path per colour, placed at x0,y0 with the given cell
// size. Callers that animate a part pass a skip so they can draw that part
// themselves.
func Paths(m Mood, x0, y0, size int, skip func(Cell) bool) []Path {
	g := Grid(m)
	byColour := map[int][]Cell{}
	for r, row := range g {
		for c := range row {
			col, ok := Colour(row[c], m.CoatColour)
			cell := Cell{Row: r, Col: c}
			if !ok || (skip != nil && skip(cell)) {
				continue
			}
			byColour[col] = append(byColour[col], cell)
		}
	}
	out := make([]Path, 0, len(order))
	for _, col := range order {
		if cells := byColour[col]; len(cells) > 0 {
			out = append(out, Path{Fill: Hex[col], D: cellsPath(cells, x0, y0, size)})
		}
	}
	return out
}

// CellsD is path data for a named set of cells — one wag position, one eye set —
// so an animated caller can put each frame in its own group.
func CellsD(cells []Cell, x0, y0, size int) string {
	return cellsPath(cells, x0, y0, size)
}

// Colour maps a grid character to its palette entry.
func Colour(ch byte, coat int) (int, bool) {
	switch ch {
	case '#':
		return coat, true
	case 'n':
		return Accent, true
	case 'o':
		return Feature, true
	}
	return 0, false
}
