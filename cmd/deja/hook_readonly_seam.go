package main

// requestWarmupIfIdle queues a background warmup unless an index rebuild is already running.
func requestWarmupIfIdle(dir string) {
	if !rebuildInProgress(dir) {
		requestWarmup(dir)
	}
}

// ensureHookSnapshotOrWarmup checks whether a hook-safe readable index snapshot
// is already available, requesting an asynchronous warmup when idle and returning false.
func ensureHookSnapshotOrWarmup(dir string) bool {
	if planIndexReady(dir) {
		return true
	}
	requestWarmupIfIdle(dir)
	return false
}

// hookRepoTree serves an mtime-valid cached repo file tree for synchronous hooks,
// triggering background refresh when expired and walking only on cold miss or mtime invalidation.
func hookRepoTree(dir, cwd string) repoFileTree {
	d := dir
	if d == "" {
		d = getActiveDejaDir()
	}
	if t, hit, expired := orientRepoTreeCached(d, cwd, true); hit {
		if expired && repoCheckoutRefreshAllowed(d) {
			requestHookRefresh(d, cwd)
		}
		return t
	}
	if repoCheckoutRefreshAllowed(d) {
		requestHookRefresh(d, cwd)
	}
	return orientRepoTreeTo(d, cwd)
}

// hookCachedRepoFiles returns the cached slash-relative repository file list for synchronous hooks.
func hookCachedRepoFiles(cwd string) []string {
	return hookRepoTree("", cwd).files
}

// hookRepoSymbolMap serves an mtime-valid cached repo symbol index for synchronous hooks,
// triggering background refresh when expired and walking only on cold miss or mtime invalidation.
func hookRepoSymbolMap(dir, cwd string) repoSymbolMap {
	d := dir
	if d == "" {
		d = getActiveDejaDir()
	}
	if idx, hit, expired := repoSymbolMapCached(d, cwd, true); hit {
		if expired && repoCheckoutRefreshAllowed(d) {
			requestHookRefresh(d, cwd)
		}
		return idx
	}
	if repoCheckoutRefreshAllowed(d) {
		requestHookRefresh(d, cwd)
	}
	return loadRepoSymbolMapTo(d, cwd)
}

// hookEnsureRepoFileByRel lazily populates the symbol map and relative path table for hooks.
func hookEnsureRepoFileByRel(dir, cwd string, qWords map[string]bool, symIdx *repoSymbolMap, byRel *map[string]repoFileEntry) {
	ensureRepoFileByRelWith(cwd, qWords, symIdx, byRel, func(targetCWD string) repoSymbolMap {
		return hookRepoSymbolMap(dir, targetCWD)
	})
}
