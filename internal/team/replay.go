package team

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ShardInput represents one in-memory JSONL member shard passed to ReplayShards.
type ShardInput struct {
	Path string
	Data []byte
}

// ReplayOptions controls filtering and TTL evaluation during shard replay.
type ReplayOptions struct {
	Now            time.Time
	IncludeExpired bool
	ProjectKey     string
}

// ReplayResult holds active replayed cards and summary counters.
type ReplayResult struct {
	Cards          []Card
	TotalEvents    int
	RetractedCount int
	ExpiredCount   int
	MalformedLines []string
}

type parsedEvent struct {
	ev        Event
	ts        time.Time
	shardPath string
	lineIdx   int
}

// ReplayDir loads all *.jsonl shards from <teamDir>/shards and deterministically replays them.
func ReplayDir(teamDir string, opts ReplayOptions) (ReplayResult, error) {
	shardsDir := filepath.Join(teamDir, "shards")
	entries, err := os.ReadDir(shardsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ReplayResult{}, nil
		}
		return ReplayResult{}, err
	}
	var inputs []ShardInput
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		rel := filepath.ToSlash(filepath.Join("shards", entry.Name()))
		data, err := os.ReadFile(filepath.Join(shardsDir, entry.Name()))
		if err != nil {
			return ReplayResult{}, err
		}
		inputs = append(inputs, ShardInput{Path: rel, Data: data})
	}
	return ReplayShards(inputs, opts)
}

// ReplayShards deterministically folds append-only member JSONL shards into active Cards.
func ReplayShards(shards []ShardInput, opts ReplayOptions) (ReplayResult, error) {
	events, malformed, totalEvents := parseAndSortShardEvents(shards)
	folded := foldReplayEvents(events)
	cards, expiredCount := collectActiveReplayCards(folded, opts)
	return ReplayResult{
		Cards:          cards,
		TotalEvents:    totalEvents,
		RetractedCount: folded.retractedCount,
		ExpiredCount:   expiredCount,
		MalformedLines: malformed,
	}, nil
}

func parseAndSortShardEvents(shards []ShardInput) ([]parsedEvent, []string, int) {
	sortedShards := slices.Clone(shards)
	slices.SortFunc(sortedShards, func(a, b ShardInput) int {
		return cmp.Compare(a.Path, b.Path)
	})

	var events []parsedEvent
	var malformed []string
	totalEvents := 0

	for _, sh := range sortedShards {
		lines := strings.Split(string(sh.Data), "\n")
		for idx, raw := range lines {
			line := strings.TrimSpace(raw)
			if line == "" {
				continue
			}
			var ev Event
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				malformed = append(malformed, fmt.Sprintf("%s:%d: %v", sh.Path, idx+1, err))
				continue
			}
			if err := ValidateEvent(&ev); err != nil {
				malformed = append(malformed, fmt.Sprintf("%s:%d: %v", sh.Path, idx+1, err))
				continue
			}
			ts, _ := time.Parse(time.RFC3339Nano, ev.TS)
			events = append(events, parsedEvent{ev: ev, ts: ts, shardPath: sh.Path, lineIdx: idx})
			totalEvents++
		}
	}

	slices.SortFunc(events, compareParsedEvents)
	return events, malformed, totalEvents
}

func compareParsedEvents(a, b parsedEvent) int {
	if c := a.ts.Compare(b.ts); c != 0 {
		return c
	}
	if c := cmp.Compare(replayEventStage(a.ev), replayEventStage(b.ev)); c != 0 {
		return c
	}
	if a.shardPath == b.shardPath {
		if c := cmp.Compare(a.lineIdx, b.lineIdx); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(a.ev.TS, b.ev.TS); c != 0 {
		return c
	}
	if c := cmp.Compare(a.ev.ID, b.ev.ID); c != 0 {
		return c
	}
	return cmp.Compare(a.ev.Op, b.ev.Op)
}

type replayFoldState struct {
	cards          map[string]*Card
	retracted      map[string]bool
	superseded     map[string]bool
	byTopic        map[string]*Card
	retractedCount int
}

func foldReplayEvents(events []parsedEvent) replayFoldState {
	st := replayFoldState{
		cards:      make(map[string]*Card),
		retracted:  make(map[string]bool),
		superseded: make(map[string]bool),
		byTopic:    make(map[string]*Card),
	}
	var deferredTargetUpserts []Event

	for _, item := range events {
		ev := item.ev
		switch ev.Op {
		case OpRetract:
			st.applyRetract(ev)
		case OpUpsert:
			if ev.TargetID != "" {
				target, ok := st.cards[ev.TargetID]
				if !ok {
					deferredTargetUpserts = append(deferredTargetUpserts, ev)
					continue
				}
				if !st.retracted[target.ID] {
					applyTargetUpsert(target, ev)
				}
				continue
			}
			st.insertCard(item)
		}
	}

	for _, ev := range deferredTargetUpserts {
		if target, ok := st.cards[ev.TargetID]; ok && !st.retracted[target.ID] {
			applyTargetUpsert(target, ev)
		}
	}
	return st
}

func (st *replayFoldState) applyRetract(ev Event) {
	if !st.retracted[ev.TargetID] {
		st.retracted[ev.TargetID] = true
		st.retractedCount++
	}
	if old, ok := st.cards[ev.TargetID]; ok && old.TopicKey != "" {
		tk := topicMapKey(old.ProjectKey, old.TopicKey)
		if cur, exists := st.byTopic[tk]; exists && cur.ID == old.ID {
			delete(st.byTopic, tk)
		}
	}
}

func (st *replayFoldState) insertCard(item parsedEvent) {
	ev := item.ev
	card := Card{
		ID:            ev.ID,
		TeamID:        ev.TeamID,
		ProjectKey:    ev.ProjectKey,
		Author:        ev.Author,
		CreatedTS:     ev.TS,
		UpdatedTS:     ev.TS,
		Kind:          ev.Kind,
		TopicKey:      ev.TopicKey,
		Summary:       ev.Summary,
		Body:          ev.Body,
		Files:         slices.Clone(ev.Files),
		Commands:      slices.Clone(ev.Commands),
		Status:        ev.Status,
		Confirmations: mergeConfirmations(nil, ev.Author, ev.Confirmations),
		TTLDays:       ev.TTLDays,
		ShardPath:     item.shardPath,
	}
	if len(card.Confirmations) >= 2 {
		card.Status = StatusVerified
	}
	if card.TopicKey != "" && !st.retracted[card.ID] {
		tk := topicMapKey(card.ProjectKey, card.TopicKey)
		if prev, ok := st.byTopic[tk]; ok {
			st.superseded[prev.ID] = true
			card.CreatedTS = prev.CreatedTS
			card.Supersedes = append(slices.Clone(prev.Supersedes), prev.ID)
			card.Confirmations = mergeConfirmations(prev.Confirmations, card.Author, card.Confirmations)
			if len(card.Confirmations) >= 2 || ev.Status == StatusVerified {
				card.Status = StatusVerified
			}
		}
		st.byTopic[tk] = &card
	}
	st.cards[card.ID] = &card
}

func collectActiveReplayCards(st replayFoldState, opts ReplayOptions) ([]Card, int) {
	out := make([]Card, 0, len(st.cards))
	expiredCount := 0
	for _, c := range st.cards {
		if st.retracted[c.ID] || st.superseded[c.ID] {
			continue
		}
		if opts.ProjectKey != "" && c.ProjectKey != opts.ProjectKey {
			continue
		}
		cardCopy := *c
		if isExpiredHandoff(cardCopy, opts.Now) {
			cardCopy.Expired = true
			expiredCount++
			if !opts.IncludeExpired {
				continue
			}
		}
		out = append(out, cardCopy)
	}
	slices.SortFunc(out, func(a, b Card) int {
		if c := compareTS(b.UpdatedTS, a.UpdatedTS); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, expiredCount
}

func isExpiredHandoff(c Card, now time.Time) bool {
	if c.Kind != KindHandoff || now.IsZero() {
		return false
	}
	ttl := c.TTLDays
	if ttl <= 0 {
		ttl = DefaultHandoffTTLDays
	}
	updatedTS, err := time.Parse(time.RFC3339Nano, c.UpdatedTS)
	if err != nil {
		return false
	}
	return now.After(updatedTS.Add(time.Duration(ttl) * 24 * time.Hour))
}

func topicMapKey(projectKey, topicKey string) string {
	return projectKey + "\x00" + topicKey
}

func mergeConfirmations(existing []string, author string, extra []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(extra)+1)
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, s := range existing {
		add(s)
	}
	add(author)
	for _, s := range extra {
		add(s)
	}
	slices.Sort(out)
	return out
}

func compareTS(a, b string) int {
	ta, erra := time.Parse(time.RFC3339Nano, a)
	tb, errb := time.Parse(time.RFC3339Nano, b)
	if erra == nil && errb == nil {
		if ta.Before(tb) {
			return -1
		}
		if ta.After(tb) {
			return 1
		}
		return 0
	}
	return cmp.Compare(a, b)
}

func replayEventStage(ev Event) int {
	switch {
	case ev.Op == OpUpsert && ev.TargetID == "":
		return 0
	case ev.Op == OpUpsert && ev.TargetID != "":
		return 1
	default:
		return 2
	}
}

func applyTargetUpsert(target *Card, ev Event) {
	target.Confirmations = mergeConfirmations(target.Confirmations, ev.Author, ev.Confirmations)
	if ev.Status == StatusVerified || len(target.Confirmations) >= 2 {
		target.Status = StatusVerified
	}
	if compareTS(ev.TS, target.UpdatedTS) > 0 {
		target.UpdatedTS = ev.TS
	}
}
