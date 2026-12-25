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
	return semanticHitsForQuery(dir, o, sidecar, query)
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
	layout := sameLayout(sidecar.Generation, gen)
	if layout && o.Role == "" {
		if hits, ok, oerr := semanticHitsByOffset(dir, o, sidecar, query, byKey); ok || oerr != nil {
			return hits, oerr
		}
	}
	return semanticHitsByKeys(dir, o, sidecar, query, byKey, layout)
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
			score:   Cosine(query, vector.Values),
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

// semanticHitsByKeys resolves semantic hits when vector offsets may have moved
// (after a rewrite or rebuild) or when a role filter requires inspecting record
// metadata. It ranks session upper bounds in memory first and reads records.bin
// only for candidate sessions in descending upper-bound order until the top-N
// cutoff proves no unread session can enter the result set.
func semanticHitsByKeys(dir string, o search.Options, sidecar Sidecar, query []float32, byKey map[string]model.Session, layout bool) ([]search.Hit, error) {
	groups := make(map[string][]match)
	for _, vector := range sidecar.Vectors {
		session, ok := byKey[vector.Key]
		if !ok {
			continue
		}
		score := Cosine(query, vector.Values)
		if math.IsNaN(score) || math.IsInf(score, 0) {
			continue
		}
		groups[vector.Key] = append(groups[vector.Key], match{
			session: session,
			vector:  vector,
			score:   score,
		})
	}
	if len(groups) == 0 {
		return []search.Hit{}, nil
	}
	top := make(map[string]match, len(groups))
	for key, list := range groups {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].score != list[j].score {
				return list[i].score > list[j].score
			}
			return list[i].vector.Offset < list[j].vector.Offset
		})
		groups[key] = list
		top[key] = list[0]
	}
	// Match semanticHitsByOffset by computing the adaptive floor from session upper bounds.
	floor := effectiveSemanticFloor(sidecar.Model, top)
	pending := make([]string, 0, len(groups))
	for key, best := range top {
		if best.score < floor {
			continue
		}
		pending = append(pending, key)
	}
	if len(pending) == 0 {
		return []search.Hit{}, nil
	}
	sort.Slice(pending, func(i, j int) bool {
		return matchBefore(top[pending[i]], top[pending[j]])
	})
	reader, err := index.OpenKeyRecordReader(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	batchSizes := []int{semanticLimit, 32, 128}
	var resolved []match
	for pos, step := 0, 0; pos < len(pending); step++ {
		if len(resolved) >= semanticLimit {
			sort.Slice(resolved, func(i, j int) bool { return matchBefore(resolved[i], resolved[j]) })
			resolved = resolved[:semanticLimit]
			if !matchBefore(top[pending[pos]], resolved[semanticLimit-1]) {
				break
			}
		}
		var end int
		if !reader.Indexed() || step >= len(batchSizes) {
			end = len(pending)
		} else {
			end = min(pos+batchSizes[step], len(pending))
		}
		if len(resolved) >= semanticLimit {
			cutoff := resolved[semanticLimit-1]
			for end > pos && !matchBefore(top[pending[end-1]], cutoff) {
				end--
			}
			if end == pos {
				break
			}
		}
		batch := pending[pos:end]
		pos = end
		batchKeys := make(map[string]bool, len(batch))
		for _, key := range batch {
			batchKeys[key] = true
		}
		records, rErr := reader.Read(batchKeys)
		if rErr != nil {
			return nil, rErr
		}
		lookup := newRecordLookup(records, layout, identOf(sidecar.Version))
		for _, key := range batch {
			for _, cand := range groups[key] {
				if cand.score < floor {
					break
				}
				found, ok := lookup.find(cand.vector)
				if !ok || !index.RecordServable(found.Record.Role, found.Record.Time, cand.session.ID, o) {
					continue
				}
				cand.record = found.Record
				resolved = append(resolved, cand)
				break
			}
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
	return out, nil
}
