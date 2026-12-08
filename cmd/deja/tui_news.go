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

func (a *tuiApp) drawNews() {
	p := a.p
	w := min(84, p.W-4)
	tw := w - 4 - 26
	if p.W < 70 {
		tw = w - 4
	}
	lines := make([][]string, 0, len(a.news))
	h := 7
	for _, it := range a.news {
		clean := strings.NewReplacer("`", "", "**", "").Replace(it)
		l := wrapLines(clean, max(10, tw-2), 3)
		lines = append(lines, l)
		h += len(l) + 1
	}
	x, y, iw := a.modalBox(w, max(h, 14))
	// modalBox cut the box to the pane, so recompute the height it kept: the
	// sprite and the lines have to stay between the borders (#6429). x and y
	// are the inner top-left, so the inner rows are y+1 to y+bh-2.
	bh := min(max(h, 14), p.H-2)
	right := x + iw
	tx := x
	// The cat is ten cells tall; on a short pane it would run out under the
	// border, so the text takes the full width instead.
	if p.W >= 70 && bh >= 14 {
		a.drawCat(x, y+1, wagFrame(a.now))
		tx = x + 26
	}
	// The title needs an inner row of its own and the footer the last row
	// below it. A box too short for both keeps the title: the footer used to
	// overwrite it when the box kept four rows, and land above it at fewer
	// (#6429).
	last := y + bh - 2
	footer := y + bh - 3
	if footer <= y+1 {
		footer = -1
	}
	if bh >= 3 {
		cx := p.Put(tx, y+1, "New in deja "+a.newsVer, bold(cText), right)
		p.Put(cx+2, y+1, "✦", fgs(cAcc), right)
	}
	// The lines stop above the footer, or at the last inner row without one.
	stop := last
	if footer >= 0 {
		stop = footer - 1
	}
	ly := y + 3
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
