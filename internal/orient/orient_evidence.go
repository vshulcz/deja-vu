package orient

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

const (
	// CommandMax is where a line stops being a command and starts being a
	// paragraph the reader skips.
	CommandMax = 72
	// EnvCommandMax caps commands carrying inline environment assignments.
	EnvCommandMax = 120
)

// Item is one cited row inside Evidence.
type Item struct {
	SessionID string    `json:"session_id"`
	Text      string    `json:"text"`
	When      time.Time `json:"when,omitzero"`
	Sessions  int       `json:"sessions,omitempty"`
}

// Evidence holds the structured evidence lists emitted by orient.
type Evidence struct {
	RecentWork      []Item `json:"recent_work"`
	OpenFriction    []Item `json:"open_friction"`
	RecentFixes     []Item `json:"recent_fixes"`
	FailingCommands []Item `json:"failing_commands"`
}

// EmptyEvidence returns an Evidence with non-nil empty slices.
func EmptyEvidence() Evidence {
	return Evidence{
		RecentWork:      []Item{},
		OpenFriction:    []Item{},
		RecentFixes:     []Item{},
		FailingCommands: []Item{},
	}
}

// EventTime returns at when present, falling back to updated for undated
// rows before filtering or ranking.
func EventTime(at, updated time.Time) time.Time {
	if at.IsZero() {
		return updated
	}
	return at
}

// Session records the visible session id and update timestamp.
type Session struct {
	ID      string
	Updated time.Time
}

// History keeps the same visible sessions for every orient section before
// ranking or limiting, without pooling errors across distinct projects.
type History struct {
	Cutoff   time.Time
	Metas    []index.SessionMeta
	Sessions map[string]Session
	Fixes    []Item
	failures map[string]Item
	scope    []string
}

// NewHistory collects visible sessions matching scope, activation, client
// policy, and the optional time window.
func NewHistory(dir string, scope []string, activation, client string, since time.Duration) *History {
	h := &History{
		Sessions: map[string]Session{},
		failures: map[string]Item{},
		scope:    slices.Clone(scope),
	}
	if since > 0 {
		h.Cutoff = time.Now().Add(-since)
	}
	pol := policy.Load()
	excluded := sources.ExcludedHarnesses()
	metas, _ := index.AllMeta(dir)
	for _, m := range metas {
		if m.Updated.Before(h.Cutoff) || !app.ProjectMatches(m.Project, scope) {
			continue
		}
		if sources.HarnessExcludedIn(excluded, m.Harness) || pol.Ignored(m.Path, m.Project) {
			continue
		}
		if !pol.AllowsClientProject(client, m.Project) {
			continue
		}
		if activation != "" && !pol.Allows(activation, m.Project) {
			continue
		}
		h.Metas = append(h.Metas, m)
		h.Sessions[m.Key()] = Session{ID: m.ID, Updated: m.Updated}
	}
	sort.Slice(h.Metas, func(i, j int) bool { return index.NewestFirstMeta(h.Metas[i], h.Metas[j]) })
	return h
}

// RecordFailure tracks the newest non-ephemeral failing command by normalized body.
func (h *History) RecordFailure(m index.SessionMeta, r index.Record, cmd string) {
	body := CommandBody(cmd)
	if h.Sessions[m.Key()].ID == "" || EphemeralCommand(body) {
		return
	}
	item := Item{SessionID: m.ID, Text: search.SafeLine(Command(body)), When: r.Time}
	if prev, ok := h.failures[body]; !ok || orientNewer(item, prev) {
		h.failures[body] = item
	}
}

func orientNewer(a, b Item) bool {
	if !a.When.Equal(b.When) {
		return a.When.After(b.When)
	}
	if a.SessionID != b.SessionID {
		return a.SessionID < b.SessionID
	}
	return a.Text < b.Text
}

// Evidence assembles recent work, open friction, fixes, and failing commands.
func (h *History) Evidence(dir string, limit int) Evidence {
	out := EmptyEvidence()
	for _, m := range h.Metas[:min(limit, len(h.Metas))] {
		out.RecentWork = append(out.RecentWork, Item{
			SessionID: m.ID,
			Text:      utf8cut.Bytes(search.SafeLine(m.Title), 140),
			When:      m.Updated,
		})
	}
	out.OpenFriction = h.friction(dir, limit)
	out.RecentFixes = append(out.RecentFixes, h.Fixes[:min(len(h.Fixes), limit)]...)
	for _, item := range h.failures {
		out.FailingCommands = append(out.FailingCommands, item)
	}
	failures := out.FailingCommands
	sort.Slice(failures, func(i, j int) bool { return orientNewer(failures[i], failures[j]) })
	out.FailingCommands = failures[:min(len(failures), limit)]
	return out
}

func orientProjectLeaf(p string) string {
	s := strings.TrimSpace(strings.ToLower(p))
	for _, prefix := range []string{model.ImportedPrefix, model.RepoOriginPrefix} {
		s = strings.TrimPrefix(s, prefix)
	}
	s = strings.ReplaceAll(s, "\\", "/")
	s = strings.TrimRight(s, "/")
	s = strings.TrimSuffix(s, ".git")
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

func orientScopedProjectGroup(recordProject string, scope []string) string {
	proj := strings.TrimSpace(recordProject)
	if proj == "" {
		return ""
	}
	if len(scope) > 0 {
		leaf := orientProjectLeaf(proj)
		if leaf != "" {
			for _, raw := range scope {
				s := strings.ToLower(strings.TrimSpace(raw))
				if s == "" {
					continue
				}
				sLeaf := orientProjectLeaf(s)
				if (sLeaf != "" && sLeaf == leaf) || (!strings.ContainsAny(s, `/\`) && strings.Contains(leaf, s)) {
					return "leaf:" + leaf
				}
			}
		}
	}
	return "proj:" + strings.ToLower(proj)
}

func (h *History) friction(dir string, limit int) []Item {
	items := []Item{}
	if len(h.scope) > 0 {
		groupSessions := map[string]map[string]bool{}
		groupCounts := map[string]map[uint64]int{}
		qualifying := map[string]bool{}
		for _, m := range h.Metas {
			if m.Project == "" || len(m.Hit) == 0 {
				continue
			}
			gk := orientScopedProjectGroup(m.Project, h.scope)
			if gk == "" {
				continue
			}
			if groupSessions[gk] == nil {
				groupSessions[gk] = map[string]bool{}
				groupCounts[gk] = map[uint64]int{}
			}
			groupSessions[gk][m.Key()] = true
			for _, hash := range m.Hit {
				groupCounts[gk][hash]++
				if groupCounts[gk][hash] == index.FrictionMinSessions {
					qualifying[gk] = true
				}
			}
		}
		if len(qualifying) > 0 {
			qualifyingGroups := make([]string, 0, len(qualifying))
			for gk := range qualifying {
				qualifyingGroups = append(qualifyingGroups, gk)
			}
			sort.Strings(qualifyingGroups)
			for _, gk := range qualifyingGroups {
				allowed := groupSessions[gk]
				walls := index.OpenFrictionWhere(dir, func(meta index.SessionMeta) bool {
					return allowed[meta.Key()]
				})
				for _, wall := range walls {
					if len(wall.Sessions) < index.FrictionMinSessions || !allowed[wall.Sessions[0].Key()] {
						continue
					}
					items = append(items, Item{
						SessionID: wall.Sessions[0].ID,
						Text:      utf8cut.Bytes(search.SafeLine(wall.Text), 140),
						When:      wall.Last,
						Sessions:  len(wall.Sessions),
					})
				}
			}
		}
	} else {
		counts := map[string]map[uint64]int{}
		projects := map[string]bool{}
		for _, m := range h.Metas {
			if m.Project == "" || len(m.Hit) == 0 {
				continue
			}
			if counts[m.Project] == nil {
				counts[m.Project] = map[uint64]int{}
			}
			for _, hash := range m.Hit {
				counts[m.Project][hash]++
				if counts[m.Project][hash] == index.FrictionMinSessions {
					projects[m.Project] = true
				}
			}
		}
		if len(projects) > 0 {
			allowed := make(map[string]bool, len(h.Sessions))
			for k := range h.Sessions {
				allowed[k] = true
			}
			walls := index.OpenFrictionGroupedByProject(dir, counts, allowed, limit)
			for _, wall := range walls {
				n := counts[wall.Project][wall.Hash]
				if n < index.FrictionMinSessions || h.Sessions[wall.Sessions[0].Key()].ID == "" {
					continue
				}
				items = append(items, Item{
					SessionID: wall.Sessions[0].ID,
					Text:      utf8cut.Bytes(search.SafeLine(wall.Text), 140),
					When:      wall.Last,
					Sessions:  n,
				})
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Sessions != items[j].Sessions {
			return items[i].Sessions > items[j].Sessions
		}
		return orientNewer(items[i], items[j])
	})
	return items[:min(limit, len(items))]
}

// CommandBody strips prompt markers, leading directory changes, and
// trailing viewer pipes without truncating the command line.
func CommandBody(cmd string) string {
	cmd = strings.TrimPrefix(strings.TrimSpace(cmd), "$ ")
	for {
		low := strings.ToLower(cmd)
		if !strings.HasPrefix(low, "cd ") {
			break
		}
		i := strings.IndexAny(cmd, ";&")
		if i < 0 || i+1 >= len(cmd) {
			break
		}
		cmd = strings.TrimSpace(strings.TrimLeft(cmd[i+1:], "&; "))
	}
	return index.StripViewerPipe(cmd)
}

// Command trims leading directory changes and caps line length on a rune boundary.
func Command(cmd string) string {
	body := CommandBody(cmd)
	limit := CommandMax
	if orientHasEnvPrefix(body) {
		limit = EnvCommandMax
	}
	if len(body) > limit {
		return strings.TrimSpace(utf8cut.Bytes(body, limit)) + "…"
	}
	return body
}

func orientHasEnvPrefix(body string) bool {
	s := strings.TrimSpace(body)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	for _, p := range []string{"export ", "source ", ". ", "env "} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	if isValidEnvAssign(fields[0]) {
		return true
	}
	for i := 0; i < len(fields) && i < 3; i++ {
		fl := strings.ToLower(strings.ReplaceAll(fields[i], "\\", "/"))
		if strings.Contains(fl, ".venv/") || strings.Contains(fl, "/venv/") {
			return true
		}
	}
	return false
}

func isValidEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i := range len(name) {
		c := name[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' || (i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

// EphemeralCommand reports whether cmd is empty or references temp/worktree probe paths.
func EphemeralCommand(cmd string) bool {
	low := strings.ToLower(strings.TrimSpace(cmd))
	if low == "" {
		return true
	}
	if containsDotWorktrees(low) {
		return true
	}
	for _, marker := range []string{
		"/private/tmp/", "/tmp/", "/var/folders/",
		"zz_probe", "zz_hunt", "origin/hunt/",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func containsDotWorktrees(low string) bool {
	s := strings.ReplaceAll(low, `\`, `/`)
	start := 0
	for start < len(s) {
		rel := strings.Index(s[start:], "/worktrees/")
		if rel < 0 {
			return false
		}
		w := start + rel
		start = w + len("/worktrees/")
		segStart := w - 1
		for segStart >= 0 && !isWorktreeCmdBoundary(s[segStart]) {
			segStart--
		}
		segStart++
		if w-segStart > 1 && s[segStart] == '.' && s[segStart:w] != ".." {
			return true
		}
	}
	return false
}

func isWorktreeCmdBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '/', '"', '\'', '=', '(':
		return true
	}
	return false
}
