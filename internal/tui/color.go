// Package tui is the terminal layer behind deja's interactive screen: raw
// mode, input decoding, and a cell canvas that redraws only what changed. The
// module has no dependencies, so this is the stdlib-only version of what a
// TUI library would provide, cut down to what one screen needs.
package tui

import (
	"os"
	"strconv"
	"strings"
)

// Color is 0 for "keep what is underneath" and otherwise 1<<24 | 0xRRGGBB,
// with an optional xterm-256 entry in bits 32-39 (flagged by bit 40) for
// terminals without truecolor.
type Color uint64

const (
	colorSet = 1 << 24
	fallback = 1 << 40
)

// With256 is c drawn as xterm entry n without truecolor, for two palette
// colours that the nearest-entry rounding would put on one entry.
func (c Color) With256(n int) Color {
	if c == 0 || n < 0 || n > 255 {
		return c
	}
	return c&(1<<25-1) | Color(n)<<32 | fallback
}

// Hex parses "#rrggbb". Anything else is 0, which draws as nothing.
func Hex(s string) Color {
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return 0
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0
	}
	return Color(v) | colorSet
}

func (c Color) rgb() (r, g, b int) {
	return int(c>>16) & 0xff, int(c>>8) & 0xff, int(c) & 0xff //nolint:gosec // each is masked to a byte
}

// Mode is how many colours the terminal can show.
type Mode int

// The modes, from most colours to none.
const (
	ModeTrue Mode = iota
	Mode256
	ModeMono
)

// DetectMode reads the environment the way most terminal programs do.
// NO_COLOR wins. COLORTERM is the only reliable truecolor signal, plus the two
// terminals that support it without setting it; everything else gets the 256
// palette, which every terminal in use today draws.
func DetectMode() Mode {
	if os.Getenv("NO_COLOR") != "" {
		return ModeMono
	}
	switch strings.ToLower(os.Getenv("COLORTERM")) {
	case "truecolor", "24bit":
		return ModeTrue
	}
	if os.Getenv("WT_SESSION") != "" || os.Getenv("TERM_PROGRAM") == "iTerm.app" {
		return ModeTrue
	}
	return Mode256
}

var cubeLevels = [6]int{0, 95, 135, 175, 215, 255}

// To256 is the xterm-256 entry a colour lands on without truecolor.
func To256(c Color) int { return to256(c) }

func nearCubeLevel(v int) int {
	switch {
	case v < 48:
		return 0
	case v <= 115:
		return 1
	case v <= 155:
		return 2
	case v <= 195:
		return 3
	case v <= 235:
		return 4
	default:
		return 5
	}
}

// to256 picks the nearest xterm-256 entry: the 6x6x6 cube or the grey ramp,
// whichever lands closer.
func to256(c Color) int {
	if c&fallback != 0 {
		return int(c>>32) & 0xff
	}
	r, g, b := c.rgb()
	ri, gi, bi := nearCubeLevel(r), nearCubeLevel(g), nearCubeLevel(b)
	cube := 16 + 36*ri + 6*gi + bi
	cr, cg, cb := cubeLevels[ri], cubeLevels[gi], cubeLevels[bi]
	avg := (r + g + b) / 3
	gi2 := min(
		// the nearest step of 8, 18, ... 238
		max(

			(avg-3)/10, 0), 23)
	gv := 8 + gi2*10
	dist := func(x, y, z int) int { return (r-x)*(r-x) + (g-y)*(g-y) + (b-z)*(b-z) }
	if dist(gv, gv, gv) < dist(cr, cg, cb) {
		return 232 + gi2
	}
	return cube
}

// Index256 turns an xterm-256 index back into a Color, so agent colours kept
// as palette numbers draw on the same canvas as everything else.
func Index256(n int) Color {
	if n < 16 || n > 255 {
		return Hex("#bcbcbc")
	}
	if n >= 232 {
		v := 8 + (n-232)*10
		return Color(v<<16|v<<8|v) | colorSet //nolint:gosec // v is at most 238
	}
	i := n - 16
	r, g, b := cubeLevels[i/36], cubeLevels[(i/6)%6], cubeLevels[i%6]
	return Color(r<<16|g<<8|b) | colorSet //nolint:gosec // cube levels are bytes
}

func appendSGRColor(buf []byte, c Color, bg bool, m Mode) []byte {
	if c == 0 || m == ModeMono {
		return buf
	}
	if bg {
		buf = append(buf, ';', '4', '8')
	} else {
		buf = append(buf, ';', '3', '8')
	}
	if m == ModeTrue {
		r, g, bl := c.rgb()
		buf = append(buf, ';', '2', ';')
		buf = strconv.AppendInt(buf, int64(r), 10)
		buf = append(buf, ';')
		buf = strconv.AppendInt(buf, int64(g), 10)
		buf = append(buf, ';')
		return strconv.AppendInt(buf, int64(bl), 10)
	}
	buf = append(buf, ';', '5', ';')
	return strconv.AppendInt(buf, int64(to256(c)), 10)
}
