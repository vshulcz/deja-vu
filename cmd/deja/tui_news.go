package main

import (
	"strings"

	"github.com/vshulcz/deja-vu/internal/tui"
)

// The first time the screen opens on a new version it says what the version
// brings, in the screen rather than on stderr after it closes: there it
// landed under whatever the screen handed over to, an agent session included.

// loadNews takes the what-changed list for this run, which also marks the
// version as seen so the plain-text notice stays quiet.
func (a *tuiApp) loadNews() {
	items, ver := whatChangedFor(a.dir)
	if len(items) == 0 {
		return
	}
	a.news, a.newsVer = items, ver
	a.modal = modalNews
}

// drawLeaving is the last frame before the screen hands the terminal to an
// agent: where the reader is going, with the session they picked.
func (a *tuiApp) drawLeaving() {
	p := a.p
	s, _ := a.current()
	x, y := max(2, (p.W-64)/2), max(1, (p.H-11)/2)
	tx := x
	if p.W >= 70 {
		a.drawCat(x, y, wagFrame(a.now))
		tx = x + 30
	}
	right := p.W - 2
	cx := p.Put(tx, y+3, "↗ ", fgs(cAcc), right)
	p.PutClip(cx, y+3, a.leaving, bold(cText), right)
	if s.ID != "" {
		head := a.headline(s)
		p.PutClip(tx, y+5, head, fgs(cSub), right)
		p.PutClip(tx, y+6, agentName(s.Harness)+" · "+tuiProject(s)+" · "+tuiAgo(s.Updated, a.now), fgs(cMuted), right)
	}
}

func (a *tuiApp) handleNews(ev tui.Event) {
	if ev.Kind == tui.EvKey {
		a.modal = modalNone
	}
}

// newsCatHeight is how many cells tall the sprite drawCat paints is: one cell
// holds two pixel rows of the twenty-two-row body.
const newsCatHeight = 11

// newsMinH is the shortest box drawNews asks modalBox for, so it holds the
// sprite beside the title and the footer.
const newsMinH = 14

func (a *tuiApp) drawNews() {
	p := a.p
	w := min(84, p.W-4)
	// The sprite is eleven cells tall and twenty-two wide, and modalBox cut
	// the box to p.H-2 rows, keeping max(h, newsMinH) of them: the sprite needs
	// newsCatHeight inner rows and the box keeps two fewer than its height. On
	// a pane too short for that the cat stays off and the text takes the full
	// width, rather than wrapping to make room for a sprite that is not drawn
	// (#6429).
	cat := p.W >= 70 && p.H-2 >= newsCatHeight+2
	tw := w - 4
	if cat {
		tw = w - 4 - 26
	}
	lines := make([][]string, 0, len(a.news))
	h := 7
	for _, it := range a.news {
		clean := strings.NewReplacer("`", "", "**", "").Replace(it)
		l := wrapLines(clean, max(10, tw-2), 3)
		lines = append(lines, l)
		h += len(l) + 1
	}
	x, y, iw := a.modalBox(w, max(h, newsMinH))
	// modalBox cut the box to the pane, and y is the first inner row: the
	// inner rows are y to y+bh-3, and y+bh-2 is the bottom border. The sprite
	// and the lines have to stay between them (#6429).
	bh := min(max(h, newsMinH), p.H-2)
	right := x + iw
	tx := x
	if cat {
		a.drawCat(x, y, wagFrame(a.now))
		tx = x + 26
	}
	// The title takes the first inner row and the footer the last, so a box
	// that kept fewer than four rows has no row left under the title for the
	// footer and draws none: it used to overwrite the title at four rows and
	// land on the bottom border at five (#6429).
	last := y + bh - 3
	footer := last
	if footer <= y {
		footer = -1
	}
	if bh >= 3 {
		cx := p.Put(tx, y, "New in deja "+a.newsVer, bold(cText), right)
		p.Put(cx+2, y, "✦", fgs(cAcc), right)
	}
	// The lines start under the title and stop above the footer, or at the
	// last inner row when there is none.
	stop := last
	if footer >= 0 {
		stop = footer - 1
	}
	ly := y + 2
lines:
	for _, l := range lines {
		for i, s := range l {
			if ly > stop {
				break lines
			}
			if i == 0 {
				p.Put(tx, ly, "•", fgs(cAcc), right)
			}
			p.PutClip(tx+2, ly, s, fgs(cText), right)
			ly++
		}
		ly++
	}
	if footer >= 0 {
		p.Put(tx, footer, "any key to go on", fgs(cMuted), right)
	}
}
