package refresh

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	pruneMaxExpCaches    = 16
	pruneMaxSymMaps      = 16
	pruneMaxRepoTrees    = 32
	pruneMaxDigestCaches = 64
	pruneExpTTL          = 7 * 24 * time.Hour
	pruneSymTTL          = 7 * 24 * time.Hour
	pruneRepoTreeTTL     = 14 * 24 * time.Hour
	pruneDigestTTL       = 14 * 24 * time.Hour
	pruneOrphanRefresh   = 10 * time.Minute
)

type cacheEntry struct {
	path string
	size int64
	mod  time.Time
}

// PruneCacheArtifacts removes stale top-level cache sidecars beside dir while
// leaving locks, temp/parked index directories, usage logs, and live refreshers untouched.
func PruneCacheArtifacts(dir string, now time.Time, processStart ProcessStartFn) (removed int, freedBytes int64) {
	if dir == "" {
		return 0, 0
	}
	clean := filepath.Clean(dir)
	parent := filepath.Dir(clean)
	prefix := filepath.Base(clean) + "."
	entries, err := os.ReadDir(parent)
	if err != nil {
		return 0, 0
	}
	host := Host()
	var expFiles, symFiles, treeFiles, digestFiles []cacheEntry
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasPrefix(name, prefix) || !ent.Type().IsRegular() {
			continue
		}
		suffix := name[len(prefix):]
		if suffix == "lock" || suffix == "tmp" || strings.HasPrefix(suffix, "parked") || suffix == "usage.jsonl" || suffix == "usage.worn" || suffix == "runs.jsonl" {
			continue
		}
		fi, err := ent.Info()
		if err != nil {
			continue
		}
		p := filepath.Join(parent, name)
		ce := cacheEntry{path: p, size: fi.Size(), mod: fi.ModTime()}
		switch {
		case strings.HasSuffix(suffix, ".refreshing"):
			if now.Sub(ce.mod) <= pruneOrphanRefresh {
				continue
			}
			b, rErr := os.ReadFile(p)
			if rErr != nil {
				continue
			}
			claim, parsed := ParseClaim(b)
			if parsed && State(claim, host, processStart) == OwnerLive {
				continue
			}
			if os.Remove(p) == nil {
				removed++
				freedBytes += ce.size
			}
		case strings.HasPrefix(suffix, "hookcache-exp-"):
			expFiles = append(expFiles, ce)
		case strings.HasPrefix(suffix, "symmap-"):
			symFiles = append(symFiles, ce)
		case strings.HasPrefix(suffix, "repotree-"):
			treeFiles = append(treeFiles, ce)
		case strings.HasPrefix(suffix, "hookcache-"):
			digestFiles = append(digestFiles, ce)
		}
	}
	r, f := pruneBucket(expFiles, pruneMaxExpCaches, pruneExpTTL, now)
	removed += r
	freedBytes += f
	r, f = pruneBucket(symFiles, pruneMaxSymMaps, pruneSymTTL, now)
	removed += r
	freedBytes += f
	r, f = pruneBucket(treeFiles, pruneMaxRepoTrees, pruneRepoTreeTTL, now)
	removed += r
	freedBytes += f
	r, f = pruneBucket(digestFiles, pruneMaxDigestCaches, pruneDigestTTL, now)
	removed += r
	freedBytes += f
	return removed, freedBytes
}

func pruneBucket(files []cacheEntry, keepMax int, maxAge time.Duration, now time.Time) (removed int, freedBytes int64) {
	if len(files) == 0 {
		return 0, 0
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].mod.Equal(files[j].mod) {
			return files[i].mod.After(files[j].mod)
		}
		return files[i].path < files[j].path
	})
	for i, ce := range files {
		if i < keepMax && now.Sub(ce.mod) <= maxAge {
			continue
		}
		if os.Remove(ce.path) == nil {
			removed++
			freedBytes += ce.size
		}
	}
	return removed, freedBytes
}
