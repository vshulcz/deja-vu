package main

import (
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/mark"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/termwidth"
	"github.com/vshulcz/deja-vu/internal/tui"
)

// layout is where the parts of the list screen go at the current size.
type layout struct {
	w, h           int
	bodyTop, bodyH int
	listX, listW   int
	prevX, prevW   int // prevW 0: no preview at this width
}

func newLayout(w, h int) layout {
	l := layout{w: w, h: h, bodyTop: 6}
	if h < 18 {
		l.bodyTop = 4
	}
	l.bodyH = h - 1 - l.bodyTop
	l.listX = 1
	if w >= 96 {
		l.listW = min(w*55/100, 74)
		l.prevX = l.listX + l.listW + 2
		l.prevW = w - l.prevX - 1
	} else {
		l.listW = w - 2
	}
	return l
}

func (a *tuiApp) render() {
	a.t.Draw(a.frame(a.t.Size()))
}

// frame draws the whole screen at one size. It reads the app's state and
// nothing else, so a test can draw a frame without a terminal.
func (a *tuiApp) frame(w, h int) *tui.Canvas {
	c := tui.NewCanvas(w, h)
	a.p.Canvas = c
	a.now = time.Now()
	if a.clock != nil {
		a.now = a.clock()
	}
	a.zones = a.zones[:0]
	c.Fill(0, 0, w, h, cBase)
	if a.leaving != "" {
		a.drawLeaving()
		return c
	}
	switch a.view {
	case viewReader:
		a.drawReader()
	case viewWelcome:
		a.drawWelcome()
	default:
		a.drawList()
	}
	if a.modal != modalNone {
		a.drawModal()
	}
	a.drawToast()
	return c
}

func (a *tuiApp) drawList() {
	l := newLayout(a.p.W, a.p.H)
	a.drawTop(l)
	a.drawSearch(l, 2)
	if l.bodyTop == 6 && len(a.rows) > 0 {
		a.drawStrip(l, 4)
	}
	if len(a.rows) == 0 {
		a.drawEmpty(l)
	} else {
		a.drawCards(l)
		if l.prevW > 0 {
			a.drawPreview(l)
		}
	}
	a.drawFooter()
}

func (a *tuiApp) drawTop(l layout) {
	p := a.p
	p.Fill(0, 0, l.w, 1, cMantle)
	x := p.Put(1, 0, "◆ deja", boldOn(cAcc, cMantle), l.w)
	x += 3
	kept := "Deleted"
	if a.keptLoaded && len(a.kept) > 0 {
		kept += " " + num(len(a.kept))
	}
	for i, name := range []string{"This project", "All projects", "Team", kept} {
		st := on(cSub, cMantle)
		if i == a.scope {
			st = tui.Style{FG: cMantle, BG: cAcc, Bold: true, Reverse: p.mono}
		}
		x0 := x
		x = p.Put(x, 0, " "+name+" ", st, l.w) + 1
		scope := i
		a.addZone(x0, 0, x, 1, func() { a.setScope(scope) })
	}
	right := a.status()
	rw := termwidth.Columns(right)
	if l.w-rw-2 > x+2 {
		p.Put(l.w-rw-1, 0, right, on(cMuted, cMantle), l.w)
	}
}

func (a *tuiApp) status() string {
	switch {
	case a.indexing:
		// Turns with the 250 ms tick, so a long read does not look stuck.
		spin := []string{"◐", "◓", "◑", "◒"}[int(a.now.UnixMilli()/250)%4]
		return spin + " reading new sessions…"
	case a.scope == scopeTeam && a.teamLoaded && !a.searching:
		return tuiCount(len(a.teamCards), "team card")
	case a.box().text != "" && !a.searching:
		return "searched " + grouped(len(a.allMeta)) + " sessions in " + formatMS(a.tookMS)
	}
	return grouped(len(a.allMeta)) + " sessions · " + num(len(a.agentsAll)) + " agents"
}

func formatMS(ms float64) string {
	if ms < 10 {
		return num(int(ms*10)/10) + "." + num(int(ms*10)%10) + " ms"
	}
	return num(int(ms)) + " ms"
}

func (a *tuiApp) drawSearch(l layout, y int) {
	p := a.p
	// The box ends on the column the preview's border and the header's
	// counts end on.
	x1 := l.w - 1
	p.Fill(2, y, x1-2, 1, cSurf)
	// The palette's prompt: ⌕ is missing from most terminal fonts, which
	// draw a fallback glyph half the size of the text around it.
	p.Put(3, y, "›", bold(cAcc), x1)
	count := ""
	switch {
	case len(a.query) == 0:
	case a.searching:
		count = "…"
	default:
		n, more := a.listedCount()
		count = num(n)
		if more {
			count += "+"
		}
	}
	limit := x1 - termwidth.Columns(count) - 2
	x := 6
	if len(a.query) == 0 {
		if !a.listFocus {
			x = p.Put(x, y, "▏", fgs(cAcc), limit)
		}
		p.PutClip(x, y, "Search everything your agents ever did", fgs(cMuted), limit)
	} else {
		x = a.drawQuery(x, y, limit)
		if !a.listFocus {
			p.Put(x, y, "▏", fgs(cAcc), limit+1)
		}
	}
	p.Put(x1-termwidth.Columns(count)-1, y, count, fgs(cMuted), x1)
}

func (a *tuiApp) drawStrip(l layout, y int) {
	if a.scope == scopeTeam {
		a.drawTeamStrip(l, y)
		return
	}
	p := a.p
	// The strip counts what the list under it holds: the machine's totals
	// over this project's list read as 137 Claude sessions above a list of 53.
	counts := a.agentsAll
	switch {
	case len(a.query) > 0 || a.scope == scopeKept:
		ss := make([]model.Session, len(a.rows))
		for i, r := range a.rows {
			ss[i] = r.s
		}
		counts = tuiAgentCounts(ss)
	case a.scope == scopeHere && a.agentsHere != nil:
		counts = a.agentsHere
	}
	x := 2
	tail := "a  filter agents"
	if len(a.filter) > 0 {
		tail = "a  filtered · change"
	}
	limit := l.w - termwidth.Columns(tail) - 12
	shown := 0
	for _, ac := range counts {
		label := 4 + termwidth.Columns(agentName(ac.h)) + len(grouped(ac.n))
		if x+label > limit {
			break
		}
		x = p.chip(x, y, ac.h, ac.n, a.filter[ac.h], l.w) + 1
		shown++
	}
	if more := len(counts) - shown; more > 0 {
		x = p.Put(x+1, y, "+"+num(more)+" more", fgs(cMuted), l.w)
	}
	x = p.Put(x+2, y, "a", bold(cAcc), l.w)
	p.Put(x+1, y, strings.TrimPrefix(tail, "a "), fgs(cMuted), l.w)
	a.addZone(2, y, l.w, y+1, func() { a.openModal(modalAgents) })
}

func (a *tuiApp) drawFooter() {
	p := a.p
	if a.view == viewReader && a.reader.finding {
		a.drawFind()
		return
	}
	y := p.H - 1
	p.Fill(0, y, p.W, 1, cMantle)
	var keys [][2]string
	switch {
	case a.view == viewReader && a.reader.team:
		keys = [][2]string{{"↑↓", "scroll"}, {"/", "find"}, {"n N", "next hit"}, {"v", "verify"}, {"x", "retract"}, {"c", "copy"}, {"esc", "back"}}
	case a.view == viewReader:
		keys = [][2]string{{"↑↓", "scroll"}, {"/", "find"}, {"n N", "next hit"}, {"[ ]", "turns"}, {"r", "resume"}, {"o", "continue in…"}, {"t", "full messages"}, {"c", "copy"}, {"esc", "back"}}
	case a.listFocus && a.scope == scopeTeam && len(a.rows) > 0:
		keys = [][2]string{{"↵", "read"}, {"v", "verify"}, {"x", "retract"}, {"c", "copy"}, {"/", "search"}, {"?", "help"}}
	case a.listFocus && len(a.rows) > 0:
		keys = [][2]string{{"↵", "read"}, {"r", "resume"}, {"o", "continue in…"}, {"c", "copy context"}, {"a", "agents"}, {"/", "search"}, {"?", "help"}}
	case a.scope == scopeTeam && len(a.query) > 0:
		keys = [][2]string{{"↑↓", "pick"}, {"↵", "read"}, {"tab", "scope"}, {"^y", "copy"}, {"^k", "commands"}, {"esc", "clear"}}
	case len(a.query) > 0:
		keys = [][2]string{{"↑↓", "pick"}, {"↵", "read"}, {"tab", "scope"}, {"^o", "continue in…"}, {"^s", a.sortHint()}, {"^k", "commands"}, {"esc", "clear"}}
	default:
		keys = [][2]string{{"type", "search"}, {"↑↓", "pick"}, {"↵", "read"}, {"tab", "scope"}, {"^k", "commands"}, {"?", "help"}, {"esc", "quit"}}
	}
	// The last key is the way out, and it keeps the right edge: at 80 columns
	// the hints ran out before it, so the one key nobody should have to guess
	// was the first to go.
	last := keys[len(keys)-1]
	end := p.W - 1 - termwidth.Columns(last[0]) - termwidth.Columns(last[1]) - 3
	x := 2
	for _, k := range keys[:len(keys)-1] {
		need := termwidth.Columns(k[0]) + termwidth.Columns(k[1]) + 6
		if x+need > end {
			break
		}
		x = p.keycap(x, y, k[0], k[1], p.W)
	}
	p.keycap(max(end, x), y, last[0], last[1], p.W)
}

func (a *tuiApp) drawToast() {
	if a.toast == "" || time.Now().After(a.toastUntil) {
		a.toast = ""
		return
	}
	if a.view == viewWelcome {
		// The welcome says it in its own place, under the progress.
		return
	}
	p := a.p
	mark, mc := "✓", cGrn
	if !a.toastGood {
		mark, mc = "!", cPeach
	}
	text := a.toast
	w := min(termwidth.Columns(text)+6, p.W-4)
	x, y := p.W-w-2, p.H-3
	p.Fill(x, y, w, 1, cSurf2)
	p.Put(x+1, y, mark, boldOn(mc, cSurf2), x+w)
	p.PutClip(x+3, y, text, on(cText, cSurf2), x+w-1)
}

// drawCat paints the mascot in half blocks: one cell holds two pixel rows,
// the upper as foreground and the lower as background.
func (a *tuiApp) drawCat(x, y int, m mark.Mood) {
	g := mark.Grid(m)
	for row := 0; row+1 < len(g); row += 2 {
		for col := range g[row] {
			top, okT := mark.Colour(g[row][col], m.CoatColour)
			bot, okB := mark.Colour(g[row+1][col], m.CoatColour)
			cx, cy := x+col, y+row/2
			switch {
			case okT && okB:
				a.p.Put(cx, cy, "▀", on(tui.Index256(top), tui.Index256(bot)), a.p.W)
			case okT:
				a.p.Put(cx, cy, "▀", fgs(tui.Index256(top)), a.p.W)
			case okB:
				a.p.Put(cx, cy, "▄", fgs(tui.Index256(bot)), a.p.W)
			}
		}
	}
}

func (a *tuiApp) drawEmpty(l layout) {
	p := a.p
	mood := mark.Nothing
	title, line := "Nothing for “"+strings.TrimSpace(string(a.query))+"”", "Not in "+grouped(len(a.allMeta))+" sessions from "+num(len(a.agentsAll))+" agents on this machine."
	switch {
	case a.searching:
		// Nothing listed yet: placeholder cards, so a slow search on a large
		// history reads as work rather than an empty screen.
		for i, y := 0, l.bodyTop+1; y+2 < l.bodyTop+l.bodyH && i < 8; i, y = i+1, y+3 {
			a.drawSkeleton(l.listX+2, y, l.listW-4, 2)
		}
		return
	case a.scope == scopeTeam:
		switch {
		case a.teamLocked:
			mood = mark.Nothing
			title, line = "Vault is locked", "Run deja unlock to view, verify, or retract team memory."
		case a.teamEmpty:
			mood = mark.Ready
			title, line = "No teams configured", "Run deja team init <remote> or deja team join <remote>."
		case a.teamErr != "":
			mood = mark.Nothing
			title, line = "Team memory unavailable", a.teamErr
		case !a.teamLoaded:
			mood = wagFrame(a.now)
			title, line = "Loading team memory…", "Reading configured team shards."
		case len(a.query) > 0:
			title, line = "Nothing in team memory for “"+strings.TrimSpace(string(a.query))+"”", "Try fewer words or check deja team status."
		default:
			mood = mark.Asleep
			title, line = "No team cards yet", "Cards arrive after deja team sync or deja remember --scope team."
		}
	case len(a.query) == 0 && a.scope == scopeKept:
		mood = mark.Ready
		title, line = "Nothing deleted yet", "When an agent cleans up its old sessions, deja keeps them here."
		if !a.keptLoaded {
			title, line = "Checking…", "Looking for sessions their agents deleted."
			mood = wagFrame(a.now)
		}
	case len(a.query) == 0:
		mood = mark.Asleep
		title, line = "No sessions here yet", "tab shows every project."
	}
	if a.scope != scopeTeam {
		if b := a.wayOut(); b.others > 0 {
			here := "this project"
			if ps := a.box().projects; len(ps) > 0 {
				here = strings.Join(ps, ", ")
			}
			line = "Not in " + here + ", but other projects have it."
		} else if b.suggest != "" {
			line = "Did you mean “" + b.suggest + "”? It finds " + tuiCount(b.found, "session") + "."
		}
	}
	cw, ch := 24, 11
	x := max((l.w-cw-6-50)/2, 2)
	y := max(l.bodyTop+(l.bodyH-ch)/2-1, l.bodyTop)
	tx := x + cw + 6
	if l.w >= 80 {
		a.drawCat(x, y, mood)
	} else {
		tx = 3
	}
	ty := y + 3
	p.PutClip(tx, ty, title, bold(cText), l.w-2)
	lines := wrapLines(line, l.w-2-tx, 3)
	for i, s := range lines {
		p.PutClip(tx, ty+2+i, s, fgs(cSub), l.w-2)
	}
	by := ty + 3 + len(lines)
	if len(a.query) == 0 || a.scope == scopeTeam {
		return
	}
	bx, right := tx, l.w-2
	button := func(k, label string, primary bool, do func()) {
		x0 := bx
		bx = p.button(bx, by, k, label, primary, right)
		a.addZone(x0, by, bx, by+1, do)
		bx += 2
	}
	b := a.wayOut()
	switch {
	case b.others > 0:
		k := "tab"
		if len(a.box().projects) > 0 {
			k = "↵"
		}
		button(k, tuiCount(b.others, "session")+" in other projects", true, func() { a.takeWayOut() })
	case b.suggest != "":
		button("↵", "Search “"+b.suggest+"”", true, func() { a.takeWayOut() })
		button("^w", "Drop a word", false, func() { a.ctrlKey('w') })
	default:
		if a.scope == scopeHere {
			button("tab", "All projects", false, func() { a.setScope(scopeAll) })
		}
		button("^w", "Drop a word", false, func() { a.ctrlKey('w') })
	}
}
