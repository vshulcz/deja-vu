package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/mark"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/termwidth"
	"github.com/vshulcz/deja-vu/internal/tui"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func (a *tuiApp) isTeamActive() bool {
	return a.scope == scopeTeam || (a.view == viewReader && a.reader.team)
}

func (a *tuiApp) currentTeamCard() (index.TeamHit, bool) {
	if a.view == viewReader && a.reader.team {
		return a.reader.teamCard, true
	}
	if a.scope == scopeTeam && a.sel >= 0 && a.sel < len(a.rows) && a.rows[a.sel].team != nil {
		return *a.rows[a.sel].team, true
	}
	return index.TeamHit{}, false
}

func teamUpdatedTime(ts string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t
	}
	return time.Time{}
}

func teamKindColor(kind string) tui.Color {
	switch kind {
	case team.KindDecision:
		return cAcc
	case team.KindGotcha:
		return cPeach
	case team.KindFix:
		return cGrn
	case team.KindTopic:
		return cYel
	case team.KindHandoff:
		return cSub
	default:
		return cMuted
	}
}

func teamStatusColor(status string, stale bool) tui.Color {
	if stale {
		return cPeach
	}
	if status == team.StatusUnverified {
		return cYel
	}
	return cGrn
}

func teamDisplayName(h index.TeamHit) string {
	if strings.TrimSpace(h.TeamName) != "" {
		return h.TeamName
	}
	return h.TeamID
}

func parseTeamQuery(q string) (text, project string) {
	var parts []string
	for tok := range strings.FieldsSeq(q) {
		if len(tok) > 3 && strings.EqualFold(tok[:3], "in:") {
			project = strings.ToLower(strings.TrimSpace(tok[3:]))
			continue
		}
		parts = append(parts, tok)
	}
	return strings.Join(parts, " "), project
}

// loadTeam fetches joined team cards off the event loop and refreshes a.rows
// when the Team tab is active.
func (a *tuiApp) loadTeam() {
	a.teamSeq++
	seq := a.teamSeq
	q := strings.TrimSpace(string(a.query))
	dir, cwd := a.dir, a.cwd
	a.searching = true
	a.spawn(func() {
		hits, locked, empty, errMsg := tuiQueryTeam(dir, cwd, q)
		a.post(func() {
			if seq != a.teamSeq {
				return
			}
			a.searching = false
			a.teamLoaded = true
			a.teamLocked = locked
			a.teamEmpty = empty
			a.teamErr = errMsg
			a.teamCards = hits
			if a.scope == scopeTeam {
				a.setTeamRows(hits)
			}
		})
	})
}

func tuiQueryTeam(dir, cwd, q string) (hits []index.TeamHit, locked, empty bool, errMsg string) {
	if vault.IsLocked(dir) {
		return nil, true, false, ""
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		return nil, false, false, err.Error()
	}
	if len(cfg.Teams) == 0 {
		return nil, false, true, ""
	}
	text, proj := parseTeamQuery(q)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opts := index.TeamQueryOptions{
		Scope:             query.ScopeTeam,
		Query:             text,
		IncludeUnverified: true,
		Limit:             200,
		RepoDir:           cwd,
	}
	if proj != "" {
		opts.RepoDir = ""
	}
	res, err := index.QueryTeamCards(ctx, dir, opts)
	if err != nil {
		if errors.Is(err, vault.ErrLocked) {
			return nil, true, false, ""
		}
		return nil, false, false, err.Error()
	}
	// When browsing or searching outside a repo that has team cards, fall back
	// to all projects across joined teams.
	if len(res.Hits) == 0 && proj == "" && cwd != "" {
		fallBack := text == ""
		if !fallBack {
			probe, probeErr := index.QueryTeamCards(ctx, dir, index.TeamQueryOptions{
				Scope:             query.ScopeTeam,
				IncludeUnverified: true,
				Limit:             1,
				RepoDir:           cwd,
			})
			if probeErr != nil {
				if errors.Is(probeErr, vault.ErrLocked) {
					return nil, true, false, ""
				}
				return nil, false, false, probeErr.Error()
			}
			fallBack = len(probe.Hits) == 0
		}
		if fallBack {
			opts.RepoDir = ""
			res, err = index.QueryTeamCards(ctx, dir, opts)
			if err != nil {
				if errors.Is(err, vault.ErrLocked) {
					return nil, true, false, ""
				}
				return nil, false, false, err.Error()
			}
		}
	}
	hits = res.Hits
	if proj != "" {
		filtered := make([]index.TeamHit, 0, len(hits))
		for _, h := range hits {
			if strings.Contains(strings.ToLower(h.ProjectKey), proj) || strings.Contains(strings.ToLower(teamDisplayName(h)), proj) {
				filtered = append(filtered, h)
			}
		}
		hits = filtered
	}
	return hits, false, false, ""
}

func (a *tuiApp) setTeamRows(hits []index.TeamHit) {
	var keep string
	listed := num(a.scope) + "\x00" + string(a.query)
	if a.sel < len(a.rows) && a.rows[a.sel].team != nil && listed == a.listed {
		keep = a.rows[a.sel].team.ID
	}
	a.listed = listed
	a.searchRows = len(a.query) > 0
	a.widened = false
	rows := make([]tuiRow, len(hits))
	for i := range hits {
		h := hits[i]
		rows[i] = tuiRow{team: &h}
	}
	scroll := a.scroll
	a.rows, a.total = rows, len(rows)
	a.sel, a.scroll = 0, 0
	if keep != "" {
		for i, r := range rows {
			if r.team != nil && r.team.ID == keep {
				a.sel, a.scroll = i, scroll
				break
			}
		}
	}
}

func (a *tuiApp) teamSectionLabel() (string, string) {
	if len(a.query) > 0 {
		return tuiCount(len(a.rows), "team card"), "matching " + strings.TrimSpace(string(a.query))
	}
	return "Team memory", grouped(a.total)
}

func (a *tuiApp) drawTeamStrip(l layout, y int) {
	p := a.p
	verified, unverified, stale := 0, 0, 0
	for _, r := range a.rows {
		if r.team == nil {
			continue
		}
		if r.team.Status == team.StatusUnverified {
			unverified++
		} else {
			verified++
		}
		if r.team.Stale {
			stale++
		}
	}
	x := 2
	x = p.Put(x, y, "verified "+num(verified), fgs(teamStatusColor(team.StatusVerified, false)), l.w)
	x = p.Put(x, y, " · ", fgs(cMuted), l.w)
	x = p.Put(x, y, "unverified "+num(unverified), fgs(teamStatusColor(team.StatusUnverified, false)), l.w)
	if stale > 0 {
		x = p.Put(x, y, " · ", fgs(cMuted), l.w)
		x = p.Put(x, y, "stale "+num(stale), fgs(teamStatusColor("", true)), l.w)
	}
	if a.listFocus {
		x = p.Put(x+2, y, "v", bold(cAcc), l.w)
		x = p.Put(x+1, y, "verify  ", fgs(cMuted), l.w)
		x = p.Put(x, y, "x", bold(cAcc), l.w)
		p.Put(x+1, y, "retract", fgs(cMuted), l.w)
	} else {
		x = p.Put(x+2, y, "esc", bold(cAcc), l.w)
		x = p.Put(x+1, y, "actions  ", fgs(cMuted), l.w)
		x = p.Put(x, y, "^k", bold(cAcc), l.w)
		p.Put(x+1, y, "commands", fgs(cMuted), l.w)
	}
}

func (a *tuiApp) drawTeamCard(l layout, i int, h index.TeamHit, y, minY, maxY int) {
	p := a.p
	sel := i == a.sel
	x0, x1 := l.listX, l.listX+l.listW
	surf := cBase
	if sel {
		surf = cSurf
	}
	lines := 3
	for k := range lines {
		yy := y + k
		if yy < minY || yy >= maxY {
			continue
		}
		p.Fill(x0+1, yy, l.listW-1, 1, surf)
		if sel {
			p.Put(x0, yy, "▌", fgs(teamKindColor(h.Kind)), x1)
			if p.mono {
				p.Put(x0, yy, ">", bold(cText), x1)
			}
		}
	}
	row := func(k int) (int, bool) { yy := y + k; return yy, yy >= minY && yy < maxY }
	terms := queryTerms(string(a.query))
	if yy, ok := row(0); ok {
		shown := strings.Join(strings.Fields(redact.SafeForDisplay(h.Summary)), " ")
		if shown == "" {
			shown = "(empty summary)"
		}
		if room := x1 - 1 - (x0 + 2); termwidth.Columns(shown) > room {
			shown = strings.TrimRight(termwidth.Cut(shown, room-1), " ") + "…"
		}
		p.putHL(x0+2, yy, shown, terms, boldOn(cText, surf), x1-1)
	}
	if yy, ok := row(1); ok {
		x := p.Put(x0+2, yy, "●", fgs(teamKindColor(h.Kind)), x1)
		mc := cMuted
		if sel {
			mc = cSub
		}
		badge := index.FormatCardStatusBadge(h.Card)
		bc := teamStatusColor(h.Status, h.Stale)
		x = p.Put(x+1, yy, redact.SafeForDisplay(h.Kind)+" ", fgs(mc), x1-1)
		x = p.Put(x, yy, badge, fgs(bc), x1-1)
		meta := " · " + redact.SafeForDisplay(teamDisplayName(h))
		if h.Author != "" {
			meta += " · " + redact.SafeForDisplay(h.Author)
		}
		if ut := teamUpdatedTime(h.UpdatedTS); !ut.IsZero() {
			meta += " · " + tuiAgo(ut, a.now)
		}
		p.PutClip(x, yy, meta, fgs(mc), x1-1)
	}
	if yy, ok := row(2); ok {
		sub := ""
		subColor := cSub
		switch {
		case h.Stale && len(h.StaleFiles) > 0:
			sub = "stale: " + strings.Join(safeTeamSlice(h.StaleFiles), ", ")
			subColor = cPeach
		case h.TopicKey != "":
			sub = "topic: " + redact.SafeForDisplay(h.TopicKey)
		case len(h.Files) > 0:
			sub = "files: " + strings.Join(safeTeamFilePaths(h.Files), ", ")
		default:
			for ln := range strings.SplitSeq(h.Body, "\n") {
				ln = strings.TrimSpace(redact.SafeForDisplay(ln))
				if ln != "" {
					sub = ln
					break
				}
			}
		}
		if sub != "" {
			p.putHL(x0+4, yy, sub, terms, on(subColor, surf), x1-1)
		}
	}
}

func (a *tuiApp) drawTeamPreview(l layout, h index.TeamHit) {
	p := a.p
	x, y, w, hgt := l.prevX, l.bodyTop, l.prevW, l.bodyH
	p.box(x, y, w, hgt, cSurf)
	ix, iw := x+2, w-4
	right := ix + iw
	cy := y + 1
	cx := p.Put(ix, cy, "●", fgs(teamKindColor(h.Kind)), right)
	cx = p.Put(cx+1, cy, redact.SafeForDisplay(h.Kind), bold(cText), right)
	badge := index.FormatCardStatusBadge(h.Card)
	bc := teamStatusColor(h.Status, h.Stale)
	cx = p.Put(cx+2, cy, badge, fgs(bc), right)
	p.PutClip(cx+2, cy, redact.SafeForDisplay(teamDisplayName(h)), fgs(cMuted), right)
	cy += 2
	bottom := y + hgt - 3
	room := func(n int) bool { return cy+n < bottom-1 }
	section := func(label string, lines []string, st func(string)) {
		if len(lines) == 0 || !room(2) {
			return
		}
		p.Put(ix, cy, label, fgs(cMuted), right)
		cy++
		for _, ln := range lines {
			if !room(1) {
				break
			}
			st(ln)
			cy++
		}
		cy++
	}
	terms := queryTerms(string(a.query))
	if h.Stale && room(2) {
		msg := "Files changed since this card was written"
		if len(h.StaleFiles) > 0 {
			msg = "Stale files: " + strings.Join(safeTeamSlice(h.StaleFiles), ", ")
		}
		p.Put(ix, cy, "◆ STALE", bold(cPeach), right)
		cy++
		for _, ln := range wrapLines(msg, iw, 2) {
			if !room(1) {
				break
			}
			p.PutClip(ix, cy, ln, fgs(cPeach), right)
			cy++
		}
		cy++
	}
	section("SUMMARY", wrapLines(redact.SafeForDisplay(h.Summary), iw, 4), func(ln string) {
		p.putHL(ix, cy, ln, terms, fgs(cText), right)
	})
	if body := strings.TrimSpace(redact.SafeForDisplay(h.Body)); body != "" {
		type prevLine struct {
			text    string
			heading bool
		}
		maxLines := max(4, bottom-4-cy)
		var lines []prevLine
		inCode := false
		for raw := range strings.SplitSeq(body, "\n") {
			raw = strings.TrimRight(raw, " \t\r")
			trimmed := strings.TrimSpace(raw)
			if strings.HasPrefix(trimmed, "```") {
				inCode = !inCode
				continue
			}
			if trimmed == "" {
				continue
			}
			if !inCode && strings.HasPrefix(trimmed, "#") {
				heading := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
				if heading != "" {
					for _, ln := range wrapLines(heading, iw, 2) {
						lines = append(lines, prevLine{text: ln, heading: true})
					}
					if len(lines) >= maxLines {
						lines = lines[:maxLines]
						break
					}
					continue
				}
			}
			for _, ln := range wrapLines(raw, iw, 2) {
				lines = append(lines, prevLine{text: ln})
			}
			if len(lines) >= maxLines {
				lines = lines[:maxLines]
				break
			}
		}
		if len(lines) > 0 && room(2) {
			p.Put(ix, cy, "BODY", fgs(cMuted), right)
			cy++
			for _, ln := range lines {
				if !room(1) {
					break
				}
				st := fgs(cSub)
				if ln.heading {
					st = bold(cAcc)
				}
				p.putHL(ix, cy, ln.text, terms, st, right)
				cy++
			}
			cy++
		}
	}
	if h.TopicKey != "" && room(1) {
		lx := p.Put(ix, cy, "TOPIC", fgs(cMuted), right)
		p.PutClip(lx+2, cy, redact.SafeForDisplay(h.TopicKey), fgs(cText), right)
		cy++
	}
	if h.Author != "" && room(1) {
		meta := redact.SafeForDisplay(h.Author)
		if len(h.Confirmations) > 0 {
			meta += " · confirmed by " + strings.Join(safeTeamSlice(h.Confirmations), ", ")
		}
		lx := p.Put(ix, cy, "AUTHOR", fgs(cMuted), right)
		p.PutClip(lx+2, cy, meta, fgs(cSub), right)
		cy++
	} else if len(h.Confirmations) > 0 && room(1) {
		lx := p.Put(ix, cy, "CONFIRMED", fgs(cMuted), right)
		p.PutClip(lx+2, cy, strings.Join(safeTeamSlice(h.Confirmations), ", "), fgs(cSub), right)
		cy++
	}
	if len(h.Files) > 0 && room(1) {
		lx := p.Put(ix, cy, "FILES", fgs(cMuted), right)
		p.PutClip(lx+2, cy, strings.Join(safeTeamFilePaths(h.Files), ", "), fgs(cText), right)
		cy++
	}
	if len(h.Commands) > 0 && room(1) {
		lx := p.Put(ix, cy, "COMMANDS", fgs(cMuted), right)
		p.PutClip(lx+2, cy, strings.Join(safeTeamSlice(h.Commands), "; "), fgs(cSub), right)
	}
	a.drawTeamActions(ix, bottom, right, h)
}

func (a *tuiApp) drawTeamActions(x, y, right int, h index.TeamHit) {
	p := a.p
	type act struct {
		k, label string
		do       func()
	}
	acts := []act{{"↵", "Read", a.openReader}}
	if h.Status == team.StatusUnverified {
		acts = append(acts, act{"v", "Verify", a.verifySelectedTeamCard})
	} else {
		acts = append(acts, act{"v", "Confirm", a.verifySelectedTeamCard})
	}
	acts = append(acts, act{"x", "Retract", a.askRetract})
	for i, ac := range acts {
		x0 := x
		x = p.button(x, y, ac.k, ac.label, i == 0, right)
		a.addZone(x0, y, x, y+1, ac.do)
		x += 2
		if x >= right {
			break
		}
	}
}

func (a *tuiApp) openTeamReader() {
	h, ok := a.currentTeamCard()
	if !ok {
		return
	}
	a.view = viewReader
	a.reader = readerState{
		team:     true,
		teamCard: h,
		terms:    queryTerms(string(a.query)),
	}
}

func (r *readerState) layoutTeam(width int) {
	r.layoutW = width
	r.lines, r.hits, r.turns = nil, nil, nil
	r.turnTop = -1
	tw := max(min(width-8, readerMeasure), 20)
	h := r.teamCard
	add := func(ln readerLine) {
		if len(r.terms) > 0 && !ln.block && ln.role == 0 && anyMarked(highlightMask([]rune(ln.text), r.terms)) {
			ln.hit = true
			r.hits = append(r.hits, len(r.lines))
		} else if len(r.terms) > 0 && ln.block && anyMarked(highlightMask([]rune(ln.text), r.terms)) {
			ln.hit = true
			r.hits = append(r.hits, len(r.lines))
		}
		r.lines = append(r.lines, ln)
	}
	meta := func(label, value string, col tui.Color) {
		if value == "" {
			return
		}
		safe := redact.SafeForDisplay(strings.ReplaceAll(value, "\t", "    "))
		for i, wrapped := range termwidth.Wrap(safe, tw) {
			if i == 0 {
				add(readerLine{text: label + "  " + wrapped, st: fgs(col), indent: 2})
			} else {
				add(readerLine{text: strings.Repeat(" ", len(label)+2) + wrapped, st: fgs(col), indent: 2})
			}
		}
	}
	add(readerLine{text: "card " + redact.SafeForDisplay(h.ID), st: bold(teamKindColor(h.Kind)), indent: 2, role: teamKindColor(h.Kind), when: index.FormatCardStatusBadge(h.Card)})
	meta("team", teamDisplayName(h), cText)
	meta("kind", h.Kind, cText)
	meta("status", index.FormatCardStatusBadge(h.Card), cSub)
	meta("author", h.Author, cSub)
	if ut := teamUpdatedTime(h.UpdatedTS); !ut.IsZero() {
		meta("updated", ut.Local().Format("2006-01-02 15:04"), cMuted)
	}
	if len(h.Confirmations) > 0 {
		meta("confirmations", strings.Join(h.Confirmations, ", "), cGrn)
	}
	if h.TopicKey != "" {
		meta("topic", h.TopicKey, cYel)
	}
	if len(h.Files) > 0 {
		paths := make([]string, 0, len(h.Files))
		for _, f := range h.Files {
			paths = append(paths, f.Path)
		}
		meta("files", strings.Join(paths, ", "), cText)
	}
	if h.Stale {
		warn := "files changed since this card was written"
		if len(h.StaleFiles) > 0 {
			warn = "changed: " + strings.Join(h.StaleFiles, ", ")
		}
		meta("stale", warn, cPeach)
	}
	if len(h.Commands) > 0 {
		meta("commands", strings.Join(h.Commands, "; "), cSub)
	}
	add(readerLine{})

	body := strings.TrimSpace(redact.SafeForDisplay(strings.ReplaceAll(h.Body, "\t", "    ")))
	summary := strings.TrimSpace(redact.SafeForDisplay(strings.ReplaceAll(h.Summary, "\t", "    ")))
	if summary != "" {
		add(readerLine{text: "summary", st: bold(cAcc), indent: 2, role: cAcc})
		for _, ln := range termwidth.Wrap(summary, tw) {
			add(readerLine{text: ln, st: bold(cText), indent: 4})
		}
		add(readerLine{})
	}
	if body != "" {
		add(readerLine{text: "body", st: bold(cSub), indent: 2, role: cSub})
		inCode := false
		for raw := range strings.SplitSeq(body, "\n") {
			raw = strings.TrimRight(raw, "\r")
			trimmed := strings.TrimSpace(raw)
			if strings.HasPrefix(trimmed, "```") {
				inCode = !inCode
				continue
			}
			if inCode {
				add(readerLine{text: raw, st: fgs(cSub), indent: 4, block: true})
				continue
			}
			if trimmed == "" {
				add(readerLine{})
				continue
			}
			if strings.HasPrefix(trimmed, "#") {
				heading := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
				if heading != "" {
					add(readerLine{text: heading, st: bold(cAcc), indent: 4})
					continue
				}
			}
			for _, ln := range termwidth.Wrap(raw, tw) {
				add(readerLine{text: ln, st: fgs(cText), indent: 4})
			}
		}
	}
	if r.hit >= len(r.hits) {
		r.hit = max(0, len(r.hits)-1)
	}
}

func (a *tuiApp) drawTeamReader() {
	p := a.p
	r := &a.reader
	h := r.teamCard
	p.Fill(0, 0, p.W, 1, cMantle)
	x := p.Put(1, 0, "◆ deja", boldOn(cAcc, cMantle), p.W)
	x = p.Put(x+3, 0, "●", on(teamKindColor(h.Kind), cMantle), p.W)
	x = p.Put(x+1, 0, redact.SafeForDisplay(h.Kind), boldOn(cText, cMantle), p.W)
	badge := index.FormatCardStatusBadge(h.Card)
	bc := teamStatusColor(h.Status, h.Stale)
	x = p.Put(x+2, 0, badge, on(bc, cMantle), p.W)
	where := r.position()
	p.PutClip(x+2, 0, redact.SafeForDisplay(teamDisplayName(h))+" · "+redact.SafeForDisplay(h.ID), on(cSub, cMantle), p.W-termwidth.Columns(where)-5)
	top, height := 2, p.H-3
	if r.layoutW != p.W {
		r.layoutTeam(p.W)
	}
	if !r.placed {
		r.placed = true
		if len(r.hits) > 0 {
			r.jump(0, height)
		}
	}
	r.clamp(height)
	if where = r.position(); where != "" {
		p.Put(p.W-termwidth.Columns(where)-2, 0, where, on(cMuted, cMantle), p.W)
	}
	for i := range height {
		n := r.top + i
		if n >= len(r.lines) {
			break
		}
		ln := r.lines[n]
		y := top + i
		if ln.role != 0 {
			p.Put(ln.indent, y, "▍", fgs(ln.role), p.W)
			px := p.Put(ln.indent+2, y, ln.text, ln.st, p.W-2)
			p.Put(px+2, y, ln.when, fgs(cMuted), p.W-2)
			continue
		}
		if ln.block {
			p.Fill(ln.indent, y, p.W-ln.indent-3, 1, cMantle)
			p.putHL(ln.indent+1, y, ln.text, r.terms, ln.st, p.W-4)
			continue
		}
		p.putHL(ln.indent, y, ln.text, r.terms, ln.st, p.W-2)
	}
	if len(r.lines) > height {
		for _, hi := range r.hits {
			y := top + hi*height/len(r.lines)
			p.Put(p.W-1, y, "▐", fgs(cMark), p.W)
		}
	}
	a.drawFooter()
}

func (a *tuiApp) handleTeamReader(ev tui.Event) {
	r := &a.reader
	page := a.p.H - 4
	if r.finding {
		a.handleFind(ev)
		return
	}
	if ev.Kind == tui.EvMouse {
		switch ev.Button {
		case tui.MouseWheelUp:
			r.top -= 3
		case tui.MouseWheelDown:
			r.top += 3
		}
		return
	}
	if ev.Kind != tui.EvKey || ev.Alt {
		return
	}
	switch ev.Key { //nolint:exhaustive // other keys do nothing here
	case tui.KeyUp:
		r.top--
	case tui.KeyDown:
		r.top++
	case tui.KeyPgUp:
		r.top -= page
	case tui.KeyPgDn:
		r.top += page
	case tui.KeyHome:
		r.top = 0
	case tui.KeyEnd:
		r.top = len(r.lines)
	case tui.KeyEsc, tui.KeyBackspace:
		a.view = viewList
	case tui.KeyCtrl:
		switch ev.Rune {
		case 'n':
			r.top++
		case 'p':
			r.top--
		case 'd':
			r.top += page / 2
		case 'u':
			r.top -= page / 2
		case 'y':
			a.copyTeamCard()
		case 'k':
			a.openPalette()
		}
	case tui.KeyRune:
		switch ev.Rune {
		case 'k':
			r.top--
		case 'j':
			r.top++
		case ' ':
			r.top += page
		case 'b':
			r.top -= page
		case 'g':
			r.top = 0
		case 'G':
			r.top = len(r.lines)
		case 'n':
			r.jump(1, a.p.H-3)
		case 'N':
			r.jump(-1, a.p.H-3)
		case '/':
			r.finding, r.find = true, nil
		case 'q':
			a.view = viewList
		case 'v':
			a.verifySelectedTeamCard()
		case 'x':
			a.askRetract()
		case 'c':
			a.copyTeamCard()
		case 'i':
			a.copyTeamCardID()
		case '?':
			a.openModal(modalHelp)
		}
	}
}

func formatTeamCardText(h index.TeamHit) string {
	var b strings.Builder
	b.WriteString("team:" + redact.SafeForDisplay(h.ID) + " [" + redact.SafeForDisplay(h.Kind) + "] " + index.FormatCardStatusBadge(h.Card) + "\n")
	if name := redact.SafeForDisplay(teamDisplayName(h)); name != "" {
		b.WriteString("team: " + name + "\n")
	}
	if h.Author != "" {
		b.WriteString("author: " + redact.SafeForDisplay(h.Author) + "\n")
	}
	if h.TopicKey != "" {
		b.WriteString("topic: " + redact.SafeForDisplay(h.TopicKey) + "\n")
	}
	if len(h.Files) > 0 {
		b.WriteString("files: " + strings.Join(safeTeamFilePaths(h.Files), ", ") + "\n")
	}
	if h.Stale && len(h.StaleFiles) > 0 {
		b.WriteString("stale: " + strings.Join(safeTeamSlice(h.StaleFiles), ", ") + "\n")
	}
	if len(h.Commands) > 0 {
		b.WriteString("commands: " + strings.Join(safeTeamSlice(h.Commands), "; ") + "\n")
	}
	b.WriteString("\n" + redact.SafeForDisplay(h.Summary) + "\n")
	if body := strings.TrimSpace(redact.SafeForDisplay(h.Body)); body != "" {
		b.WriteString("\n" + body + "\n")
	}
	return b.String()
}

func (a *tuiApp) copyTeamCard() {
	h, ok := a.currentTeamCard()
	if !ok {
		return
	}
	text := formatTeamCardText(h)
	if err := a.clip(text); err != nil {
		a.say("Could not copy: "+err.Error(), false)
		return
	}
	a.say("Team card copied · team:"+redact.SafeForDisplay(h.ID), true)
}

func (a *tuiApp) copyTeamCardID() {
	h, ok := a.currentTeamCard()
	if !ok {
		return
	}
	id := "team:" + redact.SafeForDisplay(h.ID)
	if err := a.clip(id); err != nil {
		a.say("Could not copy: "+err.Error(), false)
		return
	}
	a.say("Card id copied · "+id, true)
}

func (a *tuiApp) runTeamMutation(h index.TeamHit, verb, doneVerb string, mutate func(context.Context, *team.Entry) (team.Card, error), onDone func(team.Card)) {
	if vault.IsLocked(a.dir) {
		a.say("Vault is locked. Run deja unlock first.", false)
		return
	}
	dir := a.dir
	a.spawn(func() {
		var updated team.Card
		cfg, err := team.LoadTeamsConfig()
		if err == nil {
			entry, found := team.FindTeam(cfg, h.TeamID)
			if !found {
				err = errors.New("unknown team " + redact.SafeForDisplay(h.TeamID))
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				updated, err = mutate(ctx, entry)
				cancel()
				if err == nil {
					err = index.EnsureTeamIndex(dir, true)
				}
			}
		}
		a.post(func() {
			if err != nil {
				a.say("Could not "+verb+": "+redact.SafeForDisplay(err.Error()), false)
				return
			}
			if onDone != nil {
				onDone(updated)
			}
			a.say(doneVerb+" team:"+redact.SafeForDisplay(h.ID), true)
			a.loadTeam()
		})
	})
}

func (a *tuiApp) verifySelectedTeamCard() {
	h, ok := a.currentTeamCard()
	if !ok {
		return
	}
	a.runTeamMutation(h, "verify", "verified", func(ctx context.Context, entry *team.Entry) (team.Card, error) {
		opts := team.WriteOptions{Scrub: team.ScrubOptions{RepoRoot: teamGitRootForCWDContext(ctx, a.cwd)}}
		if _, err := team.VerifyCard(ctx, entry, h.ID, opts); err != nil {
			return team.Card{}, err
		}
		res, err := team.ReplayDir(entry.LocalDir, team.ReplayOptions{IncludeExpired: true})
		if err != nil {
			return team.Card{}, err
		}
		for _, c := range res.Cards {
			if c.ID == h.ID {
				index.EvaluateCardStaleness(ctx, a.cwd, &c)
				return c, nil
			}
		}
		return team.Card{}, errors.New("verified card missing after replay")
	}, func(updated team.Card) {
		if a.view == viewReader && a.reader.team && a.reader.teamCard.ID == h.ID {
			a.reader.teamCard.Card = updated
			a.reader.layoutW = 0
		}
	})
}

func (a *tuiApp) askRetract() {
	h, ok := a.currentTeamCard()
	if !ok {
		return
	}
	a.openModal(modalRetract)
	a.m.teamCard = h
}

func (a *tuiApp) handleRetract(ev tui.Event) {
	if ev.Alt {
		return
	}
	switch ev.Key { //nolint:exhaustive // other keys leave the prompt open
	case tui.KeyEnter, tui.KeyEsc:
		a.modal = modalNone
	case tui.KeyRune:
		switch ev.Rune {
		case 'y', 'Y':
			a.modal = modalNone
			a.retractTeamCard(a.m.teamCard)
		case 'q', 'n', 'N':
			a.modal = modalNone
		}
	}
}

func (a *tuiApp) retractTeamCard(h index.TeamHit) {
	a.runTeamMutation(h, "retract", "retracted", func(ctx context.Context, entry *team.Entry) (team.Card, error) {
		opts := team.WriteOptions{Scrub: team.ScrubOptions{RepoRoot: teamGitRootForCWDContext(ctx, a.cwd)}}
		_, err := team.RetractCard(ctx, entry, h.ID, "retracted from TUI", opts)
		return team.Card{}, err
	}, func(team.Card) {
		if a.view == viewReader && a.reader.team && a.reader.teamCard.ID == h.ID {
			a.view = viewList
		}
	})
}

func (a *tuiApp) drawRetract() {
	p := a.p
	h := a.m.teamCard
	x, y, iw := a.modalBox(80, 15)
	right := x + iw
	tx, ty := x, y
	if iw >= 64 && p.H >= 17 {
		a.drawCat(x+1, y+1, mark.Nothing)
		tx, ty = x+28, y+3
	}
	p.PutClip(tx, ty, "Retract this team card?", bold(cText), right)
	summary := strings.Join(strings.Fields(redact.SafeForDisplay(h.Summary)), " ")
	if summary == "" {
		summary = "(empty summary)"
	}
	p.PutClip(tx, ty+1, summary, fgs(cText), right)
	p.PutClip(tx, ty+2, redact.SafeForDisplay(h.Kind)+" · "+redact.SafeForDisplay(teamDisplayName(h))+" · "+redact.SafeForDisplay(h.ID), fgs(cMuted), right)
	p.PutClip(tx, ty+4, "Appends a retract tombstone to your team shard.", fgs(cSub), right)
	bx := p.button(tx, ty+7, "↵", "Keep it", true, right)
	p.button(bx+2, ty+7, "y", "Retract", false, right)
}
