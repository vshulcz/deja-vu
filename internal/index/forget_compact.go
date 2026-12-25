package index

import "maps"

// compactForgotten rewrites the index in dir from its own records after Forget
// has tombstoned sessions: records.bin, the postings and the manifest are
// filtered in one streaming pass over the existing index instead of every raw
// transcript being read and parsed again from its source.
//
// It returns false when the index on disk is not in a state this pass can
// rewrite safely (a different format, a scoped or partial build, a damaged
// record log), and the caller falls back to a full rebuild. No file is read
// from the stores here, so the index keeps whatever it held last; the next
// `deja index` picks up transcript changes as usual.
func compactForgotten(dir string, dead map[string]bool) (bool, error) {
	old, err := readManifest(dir)
	if err != nil {
		return false, nil
	}
	if old.Version != version || old.Format != onDiskFormat || old.Scope != "" || old.PartialOf != 0 || !recordsIntact(dir, old) {
		return false, nil
	}
	// A tombstone can name a session by its own key, by the OrigID it came
	// with from a peer, or by the parent whose transcript holds it (#5216) —
	// the same predicate the readers and a rebuild apply.
	sessions := make(map[string]SessionMeta, len(old.Sessions))
	omit := map[string]bool{}
	for key, meta := range old.Sessions {
		if dead[key] || isTombstonedMeta(meta, dead) {
			omit[key] = true
			continue
		}
		sessions[key] = meta
	}
	var empty map[string]SessionMeta
	if len(old.Empty) > 0 {
		empty = make(map[string]SessionMeta, len(old.Empty))
		for key, row := range old.Empty {
			if dead[key] || isTombstonedMeta(row, dead) {
				omit[key] = true
				continue
			}
			empty[key] = row
		}
	}
	compactions := make(map[string]CompactionState, len(old.Compactions))
	for key, state := range old.Compactions {
		if dead[key] || dead[state.Key()] || compactionExcluded(state) {
			continue
		}
		compactions[key] = state
	}
	if len(omit) == 0 {
		// Only a compaction packet (already written out by Forget) or rows
		// with no records matched; no record needs erasing. Settle the
		// manifest's compaction map if filtering dropped anything more.
		if len(compactions) != len(old.Compactions) {
			old.Compactions = compactions
			if err := writeManifestOnly(dir, old); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	// A kept file is kept for the sessions this build still writes from it;
	// one whose sessions were all forgotten holds no records once written and
	// a rebuild no longer keeps it (#5521).
	held := map[string]bool{}
	for _, meta := range sessions {
		for _, p := range sessionFiles(meta) {
			held[p] = true
		}
	}
	files := maps.Clone(old.Files)
	for p, f := range files {
		if f.Kept && !held[p] {
			delete(files, p)
		}
	}
	old.Sessions = sessions
	old.Files = files
	old.Empty = empty
	old.Compactions = compactions
	rp := &replacePass{
		dir:           dir,
		scope:         old.Scope,
		old:           old,
		files:         maps.Clone(old.Files),
		changed:       map[string]FileState{},
		removed:       map[string]bool{},
		kept:          map[string]bool{},
		unseen:        map[string]bool{},
		newlyKept:     map[string]bool{},
		sharedBy:      map[string][]string{},
		replaceKeys:   map[string]bool{},
		rederive:      map[string]bool{},
		takeovers:     map[string]bool{},
		aiderHeld:     map[string]bool{},
		reread:        map[string]FileState{},
		compacted:     map[string]map[string]bool{},
		compactedKeys: map[string]bool{},
		// Every omitted session is announced to the sidecars that prune by
		// key, including rows that had no record of their own to walk.
		dropped:         maps.Clone(omit),
		releasePostings: true,
		rewriteLog:      true,
		keepDeferred:    true,
	}
	return true, rp.write()
}
