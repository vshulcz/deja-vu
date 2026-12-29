package main

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/stats"
)

const (
	statsCacheFile    = "stats-cache.gob"
	statsCacheVersion = 3
)

type statsCacheEntry struct {
	Stamp     index.StatsSessionStamp
	Empty     bool
	Summary   stats.SessionSummary
	Spans     int
	SpanFiles []string
}

type statsSpanEntry struct {
	Spans int
	Files []string
}

type statsCacheFileData struct {
	Version      int
	IndexVersion int
	Generation   string
	RecordsSize  int64
	Redacted     int
	Entries      map[string]statsCacheEntry
}

func loadStatsCached(dir string) ([]stats.SessionSummary, map[string]statsSpanEntry, error) {
	sm, err := index.ReadStatsManifest(dir)
	if err != nil {
		return nil, nil, err
	}

	entries := make(map[string]statsCacheEntry, len(sm.Sessions))
	dirty := false
	var disk statsCacheFileData
	if index.ReadSidecarGob(dir, statsCacheFile, &disk) == nil &&
		disk.Version == statsCacheVersion &&
		(disk.IndexVersion == 0 || disk.IndexVersion == sm.IndexVersion) &&
		disk.Entries != nil {
		entries = disk.Entries
		if disk.IndexVersion != sm.IndexVersion ||
			disk.Generation != sm.Generation ||
			disk.RecordsSize != sm.RecordsSize ||
			disk.Redacted != sm.Redacted {
			dirty = true
		}
	} else {
		dirty = true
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
		loaded, loadErr := index.LoadSessionsForKeys(dir, needKeys, search.Options{All: true, StubToolOutput: true})
		if loadErr != nil {
			return nil, nil, loadErr
		}
		spanByKey, spanErr := index.SpanInventoryForKeys(dir, needKeys)
		if spanErr != nil {
			return nil, nil, spanErr
		}
		loadedByKey := make(map[string]model.Session, len(loaded))
		for _, s := range loaded {
			loadedByKey[s.Key()] = s
		}
		for _, k := range needKeys {
			stamp := sm.Stamps[k]
			sp := spanByKey[k]
			if s, ok := loadedByKey[k]; ok && len(s.Messages) > 0 {
				entries[k] = statsCacheEntry{
					Stamp:     stamp,
					Summary:   stats.SummarizeSession(s),
					Spans:     sp.Spans,
					SpanFiles: sp.Files,
				}
			} else {
				entries[k] = statsCacheEntry{
					Stamp:     stamp,
					Empty:     true,
					Spans:     sp.Spans,
					SpanFiles: sp.Files,
				}
			}
		}
		dirty = true
	}

	if dirty {
		_ = index.WriteSidecarGob(dir, statsCacheFile, statsCacheFileData{
			Version:      statsCacheVersion,
			IndexVersion: sm.IndexVersion,
			Generation:   sm.Generation,
			RecordsSize:  sm.RecordsSize,
			Redacted:     sm.Redacted,
			Entries:      entries,
		})
	}

	type visibleItem struct {
		ord     uint32
		key     string
		summary stats.SessionSummary
	}
	pol := policy.Load()
	excluded := sources.ExcludedHarnesses()
	ex := sources.NewExcluder()
	items := make([]visibleItem, 0, len(sm.Sessions))
	visibleSpans := make(map[string]statsSpanEntry)
	for k, meta := range sm.Sessions {
		if sources.HarnessExcludedIn(excluded, meta.Harness) || ex.Match(meta.Project) || pol.Ignored(meta.Path, meta.Project) {
			continue
		}
		entry, ok := entries[k]
		if !ok {
			continue
		}
		if entry.Spans > 0 || len(entry.SpanFiles) > 0 {
			visibleSpans[k] = statsSpanEntry{
				Spans: entry.Spans,
				Files: entry.SpanFiles,
			}
		}
		if entry.Empty {
			continue
		}
		items = append(items, visibleItem{
			ord:     meta.Ord,
			key:     k,
			summary: entry.Summary,
		})
	}
	slices.SortFunc(items, func(a, b visibleItem) int {
		if c := cmp.Compare(a.ord, b.ord); c != 0 {
			return c
		}
		return cmp.Compare(a.key, b.key)
	})
	out := make([]stats.SessionSummary, len(items))
	for i := range items {
		out[i] = items[i].summary
	}
	return out, visibleSpans, nil
}

func aggregateCachedSpans(visible map[string]statsSpanEntry, filterKeys map[string]bool) (spans, files int) {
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

func buildStatsReportFromSummaries(ss []stats.SessionSummary, a statsArgs) (stats.Report, []stats.SessionSummary) {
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
	report := stats.BuildFromSummaries(filtered, time.Now())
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
	return report, kept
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
