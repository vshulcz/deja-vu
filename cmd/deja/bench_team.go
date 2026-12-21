//go:build dejabench

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/team"
)

type teamBenchReport struct {
	Cards          int     `json:"cards"`
	Shards         int     `json:"shards"`
	Queries        int     `json:"queries"`
	IndexMS        float64 `json:"index_ms"`
	MedianQueryMS  float64 `json:"median_query_ms"`
	MedianLookupMS float64 `json:"median_lookup_ms"`
}

func runBenchTeam(args []string) error {
	jsonOutput := false
	for _, a := range args {
		if a == "--json" {
			jsonOutput = true
			continue
		}
		return errors.New("bench: usage: bench team [--json]")
	}
	rep, err := measureTeamBench()
	if err != nil {
		return err
	}
	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	fmt.Printf("team bench: %d cards across %d shards\n", rep.Cards, rep.Shards)
	fmt.Printf("  index:         %.2f ms\n", rep.IndexMS)
	fmt.Printf("  median query:  %.3f ms (%d queries)\n", rep.MedianQueryMS, rep.Queries)
	fmt.Printf("  median lookup: %.3f ms\n", rep.MedianLookupMS)
	return nil
}

func measureTeamBench() (teamBenchReport, error) {
	root, err := os.MkdirTemp("", "deja-bench-team-*")
	if err != nil {
		return teamBenchReport{}, err
	}
	defer os.RemoveAll(root)

	envKeys := []string{
		"XDG_CONFIG_HOME",
		"XDG_DATA_HOME",
		"DEJA_TEAMS_FILE",
		"DEJA_TEAMS_DIR",
		"DEJA_TEAM_DIR",
		"DEJA_TEAM_STATE_DIR",
		"DEJA_OFFLINE",
		"DEJA_INDEX",
	}
	saved := make(map[string]*string, len(envKeys))
	for _, k := range envKeys {
		if v, ok := os.LookupEnv(k); ok {
			cp := v
			saved[k] = &cp
		}
	}
	defer func() {
		for _, k := range envKeys {
			if saved[k] == nil {
				_ = os.Unsetenv(k)
			} else {
				_ = os.Setenv(k, *saved[k])
			}
		}
	}()

	dir := filepath.Join(root, "index")
	teamsDir := filepath.Join(root, "teams")
	localDir := filepath.Join(teamsDir, "bench-team")
	if err := os.MkdirAll(filepath.Join(localDir, "shards"), 0o755); err != nil {
		return teamBenchReport{}, err
	}
	_ = os.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	_ = os.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	_ = os.Setenv("DEJA_TEAMS_FILE", filepath.Join(root, "config", "teams.json"))
	_ = os.Setenv("DEJA_TEAMS_DIR", teamsDir)
	_ = os.Setenv("DEJA_TEAM_DIR", "")
	_ = os.Setenv("DEJA_TEAM_STATE_DIR", filepath.Join(root, "state"))
	_ = os.Setenv("DEJA_OFFLINE", "1")
	_ = os.Setenv("DEJA_INDEX", dir)

	if err := team.SaveManifest(localDir, team.Manifest{
		V:      team.SchemaVersion,
		TeamID: "bench-team",
		Name:   "Bench Team",
		Mode:   team.ModeAutopilot,
	}); err != nil {
		return teamBenchReport{}, err
	}

	baseEntry := team.Entry{
		ID:       "bench-team",
		Name:     "Bench Team",
		LocalDir: localDir,
		MemberID: "alice-111111",
		Mode:     team.ModeAutopilot,
	}
	if err := team.UpsertTeamEntry(baseEntry, true); err != nil {
		return teamBenchReport{}, err
	}

	members := []string{"alice-111111", "bob-222222", "carol-333333"}
	kinds := []string{team.KindDecision, team.KindGotcha, team.KindFix, team.KindTopic, team.KindHandoff}
	const totalCards = 50
	ctx := context.Background()
	cardIDs := make([]string, 0, totalCards)
	baseTS := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Minute)
	for i := range totalCards {
		entry := baseEntry
		entry.MemberID = members[i%len(members)]
		kind := kinds[i%len(kinds)]
		status := team.StatusVerified
		if i%3 == 0 {
			status = team.StatusUnverified
		}
		ev := team.Event{
			V:          team.SchemaVersion,
			Op:         team.OpUpsert,
			TeamID:     entry.ID,
			ProjectKey: "git.example.internal/bench/service",
			Author:     entry.MemberID,
			TS:         baseTS.Add(time.Duration(i) * time.Minute).Format(time.RFC3339),
			Kind:       kind,
			Summary:    fmt.Sprintf("Service card %02d for %s pool latency tuning", i, kind),
			Body:       fmt.Sprintf("## Context\nCard %02d documents retry backoff and pool limits for subsystem_%02d.\n", i, i%7),
			Files:      []team.FileRef{{Path: fmt.Sprintf("internal/svc/worker_%02d.go", i%10), Blob: fmt.Sprintf("%08x", i+1)}},
			Commands:   []string{fmt.Sprintf("go test ./internal/svc -run TestWorker%02d", i%10)},
			Status:     status,
		}
		if kind == team.KindTopic {
			ev.TopicKey = fmt.Sprintf("topic/subsys-%02d", i)
		}
		res, err := team.AppendEvent(ctx, &entry, ev, team.WriteOptions{Direct: true})
		if err != nil {
			return teamBenchReport{}, err
		}
		cardIDs = append(cardIDs, res.Event.ID)
	}

	t0 := time.Now()
	if err := index.EnsureTeamIndex(dir, true); err != nil {
		return teamBenchReport{}, err
	}
	indexMS := float64(time.Since(t0)) / float64(time.Millisecond)

	queries := []string{"pool", "backoff", "latency", "decision", "gotcha", "worker_03", "subsystem_02", "retry", "limits", "tuning"}
	queryLat := make([]float64, 0, len(queries))
	for _, q := range queries {
		start := time.Now()
		if _, err := index.QueryTeamCards(ctx, dir, index.TeamQueryOptions{
			Scope:             query.ScopeTeam,
			Query:             q,
			IncludeUnverified: true,
			Limit:             10,
		}); err != nil {
			return teamBenchReport{}, err
		}
		queryLat = append(queryLat, float64(time.Since(start))/float64(time.Millisecond))
	}

	lookupLat := make([]float64, 0, 20)
	for i := range 20 {
		id := cardIDs[(i*3)%len(cardIDs)]
		start := time.Now()
		rec, err := index.LookupTeamCard(ctx, dir, id, "", "")
		if err != nil {
			return teamBenchReport{}, err
		}
		if rec == nil {
			return teamBenchReport{}, fmt.Errorf("missing card %s during team bench", id)
		}
		lookupLat = append(lookupLat, float64(time.Since(start))/float64(time.Millisecond))
	}

	return teamBenchReport{
		Cards:          totalCards,
		Shards:         len(members),
		Queries:        len(queries),
		IndexMS:        indexMS,
		MedianQueryMS:  benchMedian(queryLat),
		MedianLookupMS: benchMedian(lookupLat),
	}, nil
}

func benchMedian(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	cp := slices.Clone(xs)
	slices.Sort(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2
}
