package main

import (
	"sort"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
)

type orientItem struct {
	SessionID string    `json:"session_id"`
	Text      string    `json:"text"`
	When      time.Time `json:"when,omitzero"`
	Sessions  int       `json:"sessions,omitempty"`
}

type orientEvidence struct {
	RecentWork      []orientItem `json:"recent_work"`
	OpenFriction    []orientItem `json:"open_friction"`
	RecentFixes     []orientItem `json:"recent_fixes"`
	FailingCommands []orientItem `json:"failing_commands"`
}

func emptyOrientEvidence() orientEvidence {
	return orientEvidence{RecentWork: []orientItem{}, OpenFriction: []orientItem{}, RecentFixes: []orientItem{}, FailingCommands: []orientItem{}}
}

// Some harnesses timestamp the session but omit timestamps on later rows.
// Use the session update only for undated events, before filtering or ranking.
func orientEventTime(at, updated time.Time) time.Time {
	if at.IsZero() {
		return updated
	}
	return at
}

type orientSession struct {
	id      string
	updated time.Time
}

// Keep the same visible sessions for every section, before ranking or limiting.
// A project substring may match multiple repositories. Never pool their errors.
type orientHistory struct {
	cutoff   time.Time
	metas    []index.SessionMeta
	sessions map[string]orientSession
	failures map[string]orientItem
	fixes    []orientItem
}

func newOrientHistory(dir string, scope []string, activation string, since time.Duration) *orientHistory {
	h := &orientHistory{sessions: map[string]orientSession{}, failures: map[string]orientItem{}}
	if since > 0 {
		h.cutoff = time.Now().Add(-since)
	}
	filter := newMetaFilter(policy.Load(), activation)
	metas, _ := index.AllMeta(dir)
	for _, m := range metas {
		if m.Updated.Before(h.cutoff) || !howProjectMatches(m.Project, scope) || !filter.allow(m) {
			continue
		}
		h.metas = append(h.metas, m)
		h.sessions[m.Key()] = orientSession{id: m.ID, updated: m.Updated}
	}
	sort.Slice(h.metas, func(i, j int) bool { return index.NewestFirstMeta(h.metas[i], h.metas[j]) })
	return h
}

func (h *orientHistory) failed(m index.SessionMeta, r index.Record, cmd string) {
	body := orientCommandBody(cmd)
	if h.sessions[m.Key()].id == "" || orientEphemeralCommand(body) {
		return
	}
	item := orientItem{SessionID: m.ID, Text: search.SafeLine(orientCommand(body)), When: r.Time}
	if prev, ok := h.failures[body]; !ok || orientNewer(item, prev) {
		h.failures[body] = item
	}
}

func orientNewer(a, b orientItem) bool {
	if !a.When.Equal(b.When) {
		return a.When.After(b.When)
	}
	if a.SessionID != b.SessionID {
		return a.SessionID < b.SessionID
	}
	return a.Text < b.Text
}

func (h *orientHistory) evidence(dir string, limit int) orientEvidence {
	out := emptyOrientEvidence()
	for _, m := range h.metas[:min(limit, len(h.metas))] {
		out.RecentWork = append(out.RecentWork, orientItem{
			SessionID: m.ID, Text: truncateToolLine(search.SafeLine(m.Title), 140), When: m.Updated,
		})
	}
	out.OpenFriction = h.friction(dir, limit)
	out.RecentFixes = append(out.RecentFixes, h.fixes[:min(len(h.fixes), limit)]...)
	for _, item := range h.failures {
		out.FailingCommands = append(out.FailingCommands, item)
	}
	failures := out.FailingCommands
	sort.Slice(failures, func(i, j int) bool { return orientNewer(failures[i], failures[j]) })
	out.FailingCommands = failures[:min(len(failures), limit)]
	return out
}

// Count eligible sessions before ranking. OpenFriction recovers the display
// text per project and skips walls whose transcripts no longer contain it.
// Its all-time ranking must not spend the limit on an older wall.
func (h *orientHistory) friction(dir string, limit int) []orientItem {
	counts := map[string]map[uint64]int{}
	projects := map[string]bool{}
	for _, m := range h.metas {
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
	items := []orientItem{}
	for project := range projects {
		walls := index.OpenFriction(dir, 0, func(p string) bool { return p == project })
		for _, wall := range walls {
			n := counts[project][wall.Hash]
			if n < index.FrictionMinSessions || h.sessions[wall.Sessions[0].Key()].id == "" {
				continue
			}
			items = append(items, orientItem{
				SessionID: wall.Sessions[0].ID, Text: truncateToolLine(search.SafeLine(wall.Text), 140),
				When: wall.Last, Sessions: n,
			})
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
