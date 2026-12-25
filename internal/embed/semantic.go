package embed

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

// semanticFloor avoids turning unrelated vectors into search results on
// high-baseline models (e.g. nomic-embed-text).
const semanticFloor = 0.55

// lowCosineFloor is the floor for embedding models whose cosine distribution
// separates relevant and unrelated passages around 0.40 rather than 0.55
// (e.g. voyage-4-large, text-embedding-3-* — #5970).
const lowCosineFloor = 0.40

// match is one vector's session, the record it came from and how close it
// scored — the unit both the served set and the held notes are kept in.
type match struct {
	session model.Session
	vector  Vector
	record  index.Record
	score   float64
}

// SemanticSearch searches every covered record and returns the best vector
// match per session. The caller is responsible for checking generation and
// endpoint availability before calling it.
func SemanticSearch(ctx context.Context, dir string, o search.Options, sidecar Sidecar, client *Client) ([]search.Hit, error) {
	query, err := client.EmbedQuery(ctx, o.Query)
	if err != nil {
		return nil, err
	}
	if vErr := sidecar.validateSearch(); vErr != nil {
		return nil, vErr
	}
	out, err := semanticHitsForQuery(dir, o, sidecar, query)
	if vErr := sidecar.validateSearch(); vErr != nil {
		return nil, vErr
	}
	return out, err
}

func semanticHitsForQuery(dir string, o search.Options, sidecar Sidecar, query []float32) ([]search.Hit, error) {
	if Stale(dir, sidecar) {
		return nil, nil
	}
	metaSessions, err := index.RecentMatching(dir, 0, o)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]model.Session, len(metaSessions))
	for _, s := range metaSessions {
		byKey[s.Key()] = s
	}
	gen, err := index.Generation(dir)
	if err != nil {
		return nil, err
	}
	if sameLayout(sidecar.Generation, gen) && o.Role == "" {
		if hits, ok, oerr := semanticHitsByOffset(dir, o, sidecar, query, byKey); ok || oerr != nil {
			return hits, oerr
		}
	}
	records, err := index.ReadRecords(dir)
	if err != nil {
		return nil, err
	}
	lookup := newRecordLookup(records, sameLayout(sidecar.Generation, gen), identOf(sidecar.Version))
	out, _ := rankVectors(o, sidecar, query, byKey, func(v Vector) (index.Record, bool) {
		found, ok := lookup.find(v)
		return found.Record, ok
	})
	return out, nil
}

const semanticLimit = 10

func matchBefore(a, b match) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	if !a.session.Updated.Equal(b.session.Updated) {
		return a.session.Updated.After(b.session.Updated)
	}
	return a.session.ID < b.session.ID
}

func semanticHitsByOffset(dir string, o search.Options, sidecar Sidecar, query []float32, byKey map[string]model.Session) ([]search.Hit, bool, error) {
	groups := make(map[string][]match)
	for _, vector := range sidecar.Vectors {
		session, ok := byKey[vector.Key]
		if !ok {
			continue
		}
		groups[vector.Key] = append(groups[vector.Key], match{
			session: session,
			vector:  vector,
			score:   sidecar.similarity(vector, query),
		})
	}
	if len(groups) == 0 {
		return []search.Hit{}, true, nil
	}
	top := make(map[string]match, len(groups))
	cursor := make(map[string]int, len(groups))
	for key, list := range groups {
		sort.Slice(list, func(i, j int) bool {
			if list[i].score != list[j].score {
				return list[i].score > list[j].score
			}
			return list[i].vector.Offset < list[j].vector.Offset
		})
		groups[key] = list
		top[key] = list[0]
	}
	floor := effectiveSemanticFloor(sidecar.Model, top)
	done := make(map[string]bool, len(groups))
	var resolved []match
	for {
		var pending []string
		for key, list := range groups {
			if done[key] {
				continue
			}
			idx := cursor[key]
			if idx >= len(list) || math.IsNaN(list[idx].score) || math.IsInf(list[idx].score, 0) || !(list[idx].score >= floor) {
				continue
			}
			pending = append(pending, key)
		}
		if len(pending) == 0 {
			break
		}
		sort.Slice(pending, func(i, j int) bool {
			return matchBefore(groups[pending[i]][cursor[pending[i]]], groups[pending[j]][cursor[pending[j]]])
		})
		if len(resolved) >= semanticLimit {
			sort.Slice(resolved, func(i, j int) bool { return matchBefore(resolved[i], resolved[j]) })
			cutoff := resolved[semanticLimit-1]
			keep := 0
			for _, key := range pending {
				if matchBefore(groups[key][cursor[key]], cutoff) {
					pending[keep] = key
					keep++
				} else {
					break
				}
			}
			pending = pending[:keep]
			if len(pending) == 0 {
				break
			}
		} else if need := semanticLimit - len(resolved); len(pending) > need {
			pending = pending[:need]
		}
		offsets := make([]int64, 0, len(pending))
		for _, key := range pending {
			offsets = append(offsets, groups[key][cursor[key]].vector.Offset)
		}
		records, err := index.ReadRecordsAt(dir, offsets)
		if err != nil {
			return nil, false, err
		}
		lookup := newRecordLookup(records, true, identOf(sidecar.Version))
		for _, key := range pending {
			cand := groups[key][cursor[key]]
			found, ok := lookup.find(cand.vector)
			if !ok {
				return nil, false, nil
			}
			if !index.RecordServable(found.Record.Role, found.Record.Time, cand.session.ID, o) {
				cursor[key]++
				continue
			}
			cand.record = found.Record
			resolved = append(resolved, cand)
			done[key] = true
		}
	}
	sort.Slice(resolved, func(i, j int) bool { return matchBefore(resolved[i], resolved[j]) })
	if len(resolved) > semanticLimit {
		resolved = resolved[:semanticLimit]
	}
	out := make([]search.Hit, 0, len(resolved))
	for _, found := range resolved {
		out = append(out, search.Hit{
			Session:    found.session,
			Count:      0,
			Snippets:   []string{search.Snippet(found.record.Text, o.Query)},
			Score:      found.score,
			Tier:       search.TierSemantic,
			TierDetail: fmt.Sprintf("%.2f", found.score),
		})
	}
	return out, true, nil
}

func effectiveSemanticFloor(modelName string, candidates map[string]match) float64 {
	low := strings.ToLower(modelName)
	for _, family := range []string{"voyage", "text-embedding-3", "embed-english", "embed-multilingual", "embed-v", "jina-embeddings"} {
		if strings.Contains(low, family) {
			return lowCosineFloor
		}
	}
	if len(candidates) >= 8 {
		scores := make([]float64, 0, len(candidates))
		for _, c := range candidates {
			scores = append(scores, c.score)
		}
		sort.Float64s(scores)
		if p50 := scores[len(scores)/2]; p50 < 0.35 {
			return max(lowCosineFloor, p50+0.20)
		}
	}
	return semanticFloor
}

func rankVectors(o search.Options, sidecar Sidecar, query []float32, byKey map[string]model.Session, find func(Vector) (index.Record, bool)) ([]search.Hit, map[string]match) {
	candidates := make(map[string]match)
	for _, vector := range sidecar.Vectors {
		session, ok := byKey[vector.Key]
		if !ok {
			continue
		}
		var record index.Record
		if find != nil {
			record, ok = find(vector)
			if !ok || !index.RecordServable(record.Role, record.Time, session.ID, o) {
				continue
			}
		}
		score := sidecar.similarity(vector, query)
		if old, ok := candidates[vector.Key]; !ok || score > old.score {
			candidates[vector.Key] = match{session: session, vector: vector, record: record, score: score}
		}
	}
	floor := effectiveSemanticFloor(sidecar.Model, candidates)
	best := make(map[string]match)
	for key, m := range candidates {
		if m.score < floor {
			continue
		}
		best[key] = m
	}
	out := make([]search.Hit, 0, len(best))
	for _, found := range best {
		out = append(out, search.Hit{
			Session:    found.session,
			Count:      0,
			Snippets:   []string{search.Snippet(found.record.Text, o.Query)},
			Score:      found.score,
			Tier:       search.TierSemantic,
			TierDetail: fmt.Sprintf("%.2f", found.score),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if !out[i].Session.Updated.Equal(out[j].Session.Updated) {
			return out[i].Session.Updated.After(out[j].Session.Updated)
		}
		return out[i].Session.ID < out[j].Session.ID
	})
	if len(out) > 10 {
		out = out[:10]
	}
	return out, best
}
