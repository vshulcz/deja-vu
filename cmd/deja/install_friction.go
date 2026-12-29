package main

import (
	"fmt"
	"sort"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// frictionRowBytes is what one row of the recurring-error list holds.
const frictionRowBytes = 79

// frictionScan is one pass over the friction summary cache: recurring errors
// and the policy/ignore counts needed by install output.
type frictionScan struct {
	rows                              []frictionRow
	sessions                          int
	withheldSessions, ignoredSessions int
	withheldOutput, ignoredOutput     int
}

type frictionRow struct {
	line      string
	when      time.Time
	n         int
	harnesses []string
	id        string
	started   time.Time
}

func scanFriction(dir string, pol policy.Policy) (*frictionScan, error) {
	type seen struct {
		sessions map[string]bool
		harness  map[string]bool
		last     time.Time
		text     string
		started  time.Time
	}
	found := map[uint64]*seen{}
	sessions := map[string]bool{}
	withheldSessions := map[string]bool{}
	ignoredSessions := map[string]bool{}
	withheldOutput := map[string]bool{}
	ignoredOutput := map[string]bool{}

	excluded := sources.ExcludedHarnesses()
	ex := sources.NewExcluder()
	if err := index.ScanFrictionSessions(dir, func(meta index.SessionMeta, entry index.FrictionSessionCache) {
		if !entry.HasToolOutput || sources.HarnessExcludedIn(excluded, meta.Harness) || ex.Match(meta.Project) {
			return
		}
		denied := !policyAllowsProject(pol, policy.ActivationSearch, meta.Project)
		ignored := !denied && pol.Ignored(meta.Path, meta.Project)
		if denied || ignored {
			key := meta.Key()
			if denied {
				withheldOutput[key] = true
				if entry.HasFriction {
					withheldSessions[key] = true
				}
			} else {
				ignoredOutput[key] = true
				if entry.HasFriction {
					ignoredSessions[key] = true
				}
			}
			return
		}
		key := meta.Key()
		sessions[key] = true
		for _, hit := range entry.Hits {
			s := found[hit.Sig]
			if s == nil {
				s = &seen{sessions: map[string]bool{}, harness: map[string]bool{}, text: hit.Line}
				found[hit.Sig] = s
			}
			s.sessions[key] = true
			s.harness[meta.Harness] = true
			if t := index.NewestStart([]index.SessionMeta{meta}); t.After(s.started) {
				s.started = t
			}
			if hit.Last.After(s.last) || s.text == "" {
				s.last = hit.Last
				s.text = hit.Line
			}
		}
	}); err != nil {
		return nil, fmt.Errorf("friction: %w", err)
	}
	var rows []frictionRow
	for sig, s := range found {
		line := normalizeEnvironmentWallText(s.text)
		if len(s.sessions) < index.FrictionMinSessions {
			continue
		}
		hs := make([]string, 0, len(s.harness))
		for h := range s.harness {
			hs = append(hs, h)
		}
		sort.Strings(hs)
		rows = append(rows, frictionRow{
			line: line, when: s.last, n: len(s.sessions), harnesses: hs,
			id: index.WallHandle(sig), started: s.started,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		li, lj := isLowSignalEnvironmentWall(rows[i].line), isLowSignalEnvironmentWall(rows[j].line)
		if li != lj {
			return !li
		}
		if rows[i].n != rows[j].n {
			return rows[i].n > rows[j].n
		}
		return rows[i].line < rows[j].line
	})
	return &frictionScan{
		rows: rows, sessions: len(sessions),
		withheldSessions: len(withheldSessions), ignoredSessions: len(ignoredSessions),
		withheldOutput: len(withheldOutput), ignoredOutput: len(ignoredOutput),
	}, nil
}

func trimFriction(l string) string {
	return truncatePlanBytes(search.SafeLine(l), frictionRowBytes)
}
