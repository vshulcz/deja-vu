package main

import (
	"fmt"
	"os"
	"slices"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/stats"
)

const (
	statsCacheFile    = "stats-cache.gob"
	statsCacheVersion = 4
)

type statsCacheEntry struct {
	Stamp   index.StatsSessionStamp
	Empty   bool
	Summary stats.SessionSummary
	index.SessionSpans
}

type statsCacheFileData struct {
	Version int
	index.StatsLog
	Entries map[string]statsCacheEntry
}

func loadStatsCached(dir string) ([]stats.SessionSummary, map[string]index.SessionSpans, error) {
	sm, err := index.ReadStatsManifest(dir)
	if err != nil {
		return nil, nil, err
	}

	var disk statsCacheFileData
	var entries map[string]statsCacheEntry
	if index.ReadSidecarGob(dir, statsCacheFile, &disk) == nil && disk.Version == statsCacheVersion {
		if changed, ok := sm.AppendedKeys(disk.StatsLog); ok {
			entries = disk.Entries
			for _, key := range changed {
				delete(entries, key)
			}
		}
	}
	dirty := entries == nil || disk.StatsLog != sm.StatsLog
	if entries == nil {
		entries = make(map[string]statsCacheEntry, len(sm.Sessions))
	}
	for k := range entries {
		if _, ok := sm.Sessions[k]; !ok {
			delete(entries, k)
			dirty = true
		}
	}

	var needKeys []string
	for k, stamp := range sm.Stamps {
		entry, ok := entries[k]
		if !ok || entry.Stamp != stamp {
			needKeys = append(needKeys, k)
		}
	}

	if len(needKeys) > 0 {
		loaded, spans, loadErr := sm.LoadSessions(needKeys)
		if loadErr != nil {
			return nil, nil, loadErr
		}
		for _, s := range loaded {
			key := s.Key()
			entry := statsCacheEntry{Stamp: sm.Stamps[key], SessionSpans: spans[key], Empty: len(s.Messages) == 0}
			if !entry.Empty {
				entry.Summary = stats.SummarizeSession(s)
			}
			entries[key] = entry
		}
		dirty = true
	}

	if dirty {
		_ = index.WriteSidecarGob(dir, statsCacheFile, statsCacheFileData{
			Version:  statsCacheVersion,
			StatsLog: sm.StatsLog,
			Entries:  entries,
		})
	}

	pol := policy.Load()
	excluded := sources.ExcludedHarnesses()
	ex := sources.NewExcluder()
	keys := make([]string, 0, len(sm.Sessions))
	visibleSpans := make(map[string]index.SessionSpans)
	for k, meta := range sm.Sessions {
		if sources.HarnessExcludedIn(excluded, meta.Harness) || ex.Match(meta.Project) || pol.Ignored(meta.Path, meta.Project) {
			continue
		}
		entry, ok := entries[k]
		if !ok {
			continue
		}
		if entry.Spans > 0 && policyAllowsProject(pol, policy.ActivationSearch, meta.Project) {
			visibleSpans[k] = entry.SessionSpans
		}
		if !entry.Empty {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	out := make([]stats.SessionSummary, len(keys))
	for i, key := range keys {
		out[i] = entries[key].Summary
	}
	return out, visibleSpans, nil
}

func aggregateCachedSpans(visible map[string]index.SessionSpans, filterKeys map[string]bool) (spans, files int) {
	if len(visible) == 0 {
		return 0, 0
	}
	seen := map[string]bool{}
	for k, e := range visible {
		if filterKeys != nil && !filterKeys[k] {
			continue
		}
		spans += e.Spans
		for _, f := range e.Files {
			seen[f] = true
		}
	}
	return spans, len(seen)
}

func buildStatsReportFromSummaries(ss []stats.SessionSummary, a statsArgs) (stats.Report, []stats.SessionSummary, []stats.SessionSummary) {
	pol := policy.Load()
	kept := make([]stats.SessionSummary, 0, len(ss))
	var withheld []stats.SessionSummary
	for _, s := range ss {
		if policyAllowsProject(pol, policy.ActivationSearch, s.Project) {
			kept = append(kept, s)
			continue
		}
		withheld = append(withheld, s)
	}
	policyHidden := len(stats.FilterSummaries(withheld, a.options))
	if note := policyHiddenNote(policy.ActivationSearch, policyHidden); note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
	filtered := stats.FilterSummaries(kept, a.options)
	report := stats.BuildFromSummaries(filtered, a.options.Clock())
	for _, s := range filtered {
		if !model.IsImportedProject(s.Project) && transcriptGone(model.Session{
			ID:      s.ID,
			Harness: s.Harness,
			Path:    s.Path,
		}) {
			report.PreservedSessions++
		}
	}
	report.PolicyWithheld = policyHidden
	report.EmptiedByPolicy = report.TotalSessions == 0 && policyHidden > 0
	return report, kept, filtered
}

func sshSyncTipSummaries(dir string, ss []stats.SessionSummary) string {
	sentinel := dir + ".synctip"
	if _, err := os.Stat(sentinel); err == nil {
		return ""
	}
	sshSessions := 0
	for _, s := range ss {
		if s.HasSSH {
			sshSessions++
		}
	}
	if sshSessions < 5 {
		return ""
	}
	_ = atomicfile.Write(sentinel, []byte("shown"), 0o600)
	return fmt.Sprintf("tip: %d session%s mention ssh — if you work across machines, `deja sync ssh <host>` carries this memory along (shown once)", sshSessions, pluralS(sshSessions))
}
