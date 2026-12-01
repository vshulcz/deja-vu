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
