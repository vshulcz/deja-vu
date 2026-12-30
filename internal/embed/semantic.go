package embed

import (
	"cmp"
	"context"
	"fmt"
	"slices"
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

// A query may score hundreds of thousands of vectors. Keep each candidate
// pointer-free and refer back to the immutable sidecar for its record identity.
type scoredVector struct {
	index int
	score float64
}

type match struct {
	session model.Session
	record  index.Record
	score   float64
}

type semanticRanking struct {
	groups map[string][]scoredVector
	top    map[string]match
	floor  float64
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
	gen, err := index.Generation(dir)
	if err != nil {
		return nil, err
	}
	ranking := rankSemanticCandidates(sidecar, query, metaSessions)
	if len(ranking.groups) == 0 {
		return []search.Hit{}, nil
	}
	layout := sameLayout(sidecar.Generation, gen)
	if layout && o.Role == "" {
		if hits, ok, oerr := semanticHitsByOffset(dir, o, sidecar, ranking); ok || oerr != nil {
			return hits, oerr
		}
	}
	return semanticHitsByKeys(dir, o, sidecar, ranking, layout)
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

// Score and order each session once. A failed offset lookup can reuse the
// entire ranking, including candidates skipped by the offset reader.
func rankSemanticCandidates(sidecar Sidecar, query []float32, sessions []model.Session) semanticRanking {
	byKey := make(map[string]int, len(sessions))
	for i := range sessions {
		byKey[sessions[i].Key()] = i
	}
	groups := make(map[string][]scoredVector)
	for i, v := range sidecar.Vectors {
		if _, ok := byKey[v.Key]; !ok {
			continue
		}
		groups[v.Key] = append(groups[v.Key], scoredVector{index: i, score: Cosine(query, v.Values)})
	}
	top := make(map[string]match, len(groups))
	for key, list := range groups {
		slices.SortStableFunc(list, func(a, b scoredVector) int {
			if a.score != b.score {
				return cmp.Compare(b.score, a.score)
			}
			return cmp.Compare(sidecar.Vectors[a.index].Offset, sidecar.Vectors[b.index].Offset)
		})
		top[key] = match{session: sessions[byKey[key]], score: list[0].score}
	}
	return semanticRanking{groups: groups, top: top, floor: effectiveSemanticFloor(sidecar.Model, top)}
}

func semanticHitsByOffset(dir string, o search.Options, sidecar Sidecar, ranking semanticRanking) ([]search.Hit, bool, error) {
	groups, floor := ranking.groups, ranking.floor
	cursor := make(map[string]int, len(groups))
	current := func(key string) scoredVector { return groups[key][cursor[key]] }
	currentMatch := func(key string) match {
		m := ranking.top[key]
		m.score = current(key).score
		return m
	}
	done := make(map[string]bool, len(groups))
	var resolved []match
	for {
		var pending []string
		for key, list := range groups {
			if done[key] {
				continue
			}
			idx := cursor[key]
			if idx >= len(list) || list[idx].score < floor {
				continue
			}
			pending = append(pending, key)
		}
		if len(pending) == 0 {
			break
		}
		sort.Slice(pending, func(i, j int) bool {
			return matchBefore(currentMatch(pending[i]), currentMatch(pending[j]))
		})
		if len(resolved) >= semanticLimit {
			sort.Slice(resolved, func(i, j int) bool { return matchBefore(resolved[i], resolved[j]) })
			cutoff := resolved[semanticLimit-1]
			keep := 0
			for _, key := range pending {
				if matchBefore(currentMatch(key), cutoff) {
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
			offsets = append(offsets, sidecar.Vectors[current(key).index].Offset)
		}
		records, err := index.ReadRecordsAt(dir, offsets)
		if err != nil {
			return nil, false, err
		}
		lookup := newRecordLookup(records, true, identOf(sidecar.Version))
		for _, key := range pending {
			cand := currentMatch(key)
			found, ok := lookup.find(sidecar.Vectors[current(key).index])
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
	return semanticResults(resolved, o.Query), true, nil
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
func semanticHitsByKeys(dir string, o search.Options, sidecar Sidecar, ranking semanticRanking, layout bool) ([]search.Hit, error) {
	groups, top, floor := ranking.groups, ranking.top, ranking.floor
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
			session := top[key].session
			for _, cand := range groups[key] {
				if cand.score < floor {
					break
				}
				found, ok := lookup.find(sidecar.Vectors[cand.index])
				if !ok || !index.RecordServable(found.Record.Role, found.Record.Time, session.ID, o) {
					continue
				}
				resolved = append(resolved, match{session: session, score: cand.score, record: found.Record})
				break
			}
		}
	}
	return semanticResults(resolved, o.Query), nil
}

func semanticResults(resolved []match, query string) []search.Hit {
	sort.Slice(resolved, func(i, j int) bool { return matchBefore(resolved[i], resolved[j]) })
	if len(resolved) > semanticLimit {
		resolved = resolved[:semanticLimit]
	}
	out := make([]search.Hit, 0, len(resolved))
	for _, found := range resolved {
		out = append(out, search.Hit{
			Session:    found.session,
			Count:      0,
			Snippets:   []string{search.Snippet(found.record.Text, query)},
			Score:      found.score,
			Tier:       search.TierSemantic,
			TierDetail: fmt.Sprintf("%.2f", found.score),
		})
	}
	return out
}
