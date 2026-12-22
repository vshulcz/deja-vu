package index

import (
	"os"
	"sync/atomic"
	"time"
)

var (
	totalHardwareSyncs atomic.Int64
	totalBucketFlushes atomic.Int64
	totalSyncNanos     atomic.Int64

	syncCommitHook         = func(f *os.File) error { return f.Sync() }
	syncBucketPlatformHook = flushBucketPlatform
)

type syncSnapshot struct {
	hardwareSyncs int64
	bucketFlushes int64
	syncNanos     int64
}

func currentSyncSnapshot() syncSnapshot {
	return syncSnapshot{
		hardwareSyncs: totalHardwareSyncs.Load(),
		bucketFlushes: totalBucketFlushes.Load(),
		syncNanos:     totalSyncNanos.Load(),
	}
}

func (a syncSnapshot) sub(b syncSnapshot) syncSnapshot {
	return syncSnapshot{
		hardwareSyncs: a.hardwareSyncs - b.hardwareSyncs,
		bucketFlushes: a.bucketFlushes - b.bucketFlushes,
		syncNanos:     a.syncNanos - b.syncNanos,
	}
}

// syncCommitFile flushes a commit authority (records.bin, manifest.gob,
// sessions.bin, or record scrubs) with a full hardware cache barrier.
func syncCommitFile(f *os.File) error {
	start := time.Now()
	err := syncCommitHook(f)
	totalSyncNanos.Add(time.Since(start).Nanoseconds())
	totalHardwareSyncs.Add(1)
	return err
}

// syncBucketData pushes dirty bucket pages out of the OS cache manager to the
// storage queue without a per-bucket hardware write-cache barrier when the
// platform supports it. Commit authorities call syncCommitFile afterward to
// seal durability with a single barrier.
func syncBucketData(f *os.File) error {
	start := time.Now()
	hardwareBarrier, err := syncBucketPlatformHook(f)
	totalSyncNanos.Add(time.Since(start).Nanoseconds())
	totalBucketFlushes.Add(1)
	if hardwareBarrier {
		totalHardwareSyncs.Add(1)
	}
	return err
}

// noteAtomicHardwareSync records a full hardware barrier executed inside
// atomicfile.Write via writeSealedAtomicStat.
func noteAtomicHardwareSync(elapsed time.Duration) {
	totalSyncNanos.Add(elapsed.Nanoseconds())
	totalHardwareSyncs.Add(1)
}
