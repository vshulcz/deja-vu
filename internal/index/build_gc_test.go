package index

import (
	"math"
	"runtime/debug"
	"testing"
)

func TestTightenGCForBuildMemoryLimit(t *testing.T) {
	restoreMem := func(prev int64) {
		debug.SetMemoryLimit(prev)
	}
	restoreGC := func(prev int) {
		debug.SetGCPercent(prev)
	}

	t.Run("applies and restores limit for warmup sentinel", func(t *testing.T) {
		t.Setenv("GOGC", "")
		t.Setenv("GOMEMLIMIT", "")
		t.Setenv("DEJA_WARMUP_SENTINEL", "/tmp/deja-test.refreshing")
		t.Setenv("DEJA_HOOK_REFRESH", "")

		prevLimit := debug.SetMemoryLimit(math.MaxInt64)
		defer restoreMem(prevLimit)
		prevGC := debug.SetGCPercent(100)
		defer restoreGC(prevGC)

		done := TightenGCForBuild()
		if got := debug.SetMemoryLimit(-1); got != buildMemoryLimit {
			t.Fatalf("memory limit during detached warmup = %d, want %d", got, buildMemoryLimit)
		}
		done()
		if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
			t.Fatalf("memory limit after release = %d, want %d", got, int64(math.MaxInt64))
		}
	})

	t.Run("applies and restores limit for hook refresh with nesting", func(t *testing.T) {
		t.Setenv("GOGC", "")
		t.Setenv("GOMEMLIMIT", "")
		t.Setenv("DEJA_WARMUP_SENTINEL", "")
		t.Setenv("DEJA_HOOK_REFRESH", "1")

		prevLimit := debug.SetMemoryLimit(math.MaxInt64)
		defer restoreMem(prevLimit)
		prevGC := debug.SetGCPercent(100)
		defer restoreGC(prevGC)

		done1 := TightenGCForBuild()
		done2 := TightenGCForBuild()
		if got := debug.SetMemoryLimit(-1); got != buildMemoryLimit {
			t.Fatalf("memory limit during nested hook refresh = %d, want %d", got, buildMemoryLimit)
		}
		done1()
		if got := debug.SetMemoryLimit(-1); got != buildMemoryLimit {
			t.Fatalf("memory limit released early = %d, want %d", got, buildMemoryLimit)
		}
		done2()
		if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
			t.Fatalf("memory limit after final release = %d, want %d", got, int64(math.MaxInt64))
		}
	})

	t.Run("skips when GOMEMLIMIT or GOGC is set", func(t *testing.T) {
		for _, env := range []struct {
			key, val string
		}{
			{"GOMEMLIMIT", "2GiB"},
			{"GOGC", "80"},
		} {
			t.Run(env.key, func(t *testing.T) {
				t.Setenv("GOGC", "")
				t.Setenv("GOMEMLIMIT", "")
				t.Setenv(env.key, env.val)
				t.Setenv("DEJA_WARMUP_SENTINEL", "/tmp/deja-test.refreshing")
				t.Setenv("DEJA_HOOK_REFRESH", "1")

				prevLimit := debug.SetMemoryLimit(math.MaxInt64)
				defer restoreMem(prevLimit)
				prevGC := debug.SetGCPercent(100)
				defer restoreGC(prevGC)

				done := TightenGCForBuild()
				if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
					t.Fatalf("memory limit changed with %s=%s: got %d", env.key, env.val, got)
				}
				done()
			})
		}
	})

	t.Run("tightens GOGC when default detached GOMEMLIMIT marker is present", func(t *testing.T) {
		t.Run("matching default value", func(t *testing.T) {
			t.Setenv("GOGC", "")
			t.Setenv("GOMEMLIMIT", defaultMemoryLimitVal)
			t.Setenv(defaultMemoryLimitEnv, "1")
			t.Setenv("DEJA_WARMUP_SENTINEL", "")
			t.Setenv("DEJA_HOOK_REFRESH", "1")

			prevLimit := debug.SetMemoryLimit(math.MaxInt64)
			defer restoreMem(prevLimit)
			prevGC := debug.SetGCPercent(100)
			defer restoreGC(prevGC)

			done := TightenGCForBuild()
			if got := debug.SetGCPercent(-1); got != buildGCPercent {
				t.Fatalf("GC percent with default marker = %d, want %d", got, buildGCPercent)
			}
			if got := debug.SetMemoryLimit(-1); got != buildMemoryLimit {
				t.Fatalf("memory limit with default marker = %d, want %d", got, buildMemoryLimit)
			}
			done()
			if got := debug.SetGCPercent(-1); got != 100 {
				t.Fatalf("GC percent after release = %d, want 100", got)
			}
			if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
				t.Fatalf("memory limit after release = %d, want %d", got, int64(math.MaxInt64))
			}
		})

		t.Run("custom GOMEMLIMIT overrides marker", func(t *testing.T) {
			t.Setenv("GOGC", "")
			t.Setenv("GOMEMLIMIT", "2GiB")
			t.Setenv(defaultMemoryLimitEnv, "1")
			t.Setenv("DEJA_WARMUP_SENTINEL", "")
			t.Setenv("DEJA_HOOK_REFRESH", "1")

			prevLimit := debug.SetMemoryLimit(math.MaxInt64)
			defer restoreMem(prevLimit)
			prevGC := debug.SetGCPercent(100)
			defer restoreGC(prevGC)

			done := TightenGCForBuild()
			if got := debug.SetGCPercent(-1); got != 100 {
				t.Fatalf("GC percent changed with custom GOMEMLIMIT: got %d, want 100", got)
			}
			if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 {
				t.Fatalf("memory limit changed with custom GOMEMLIMIT: got %d", got)
			}
			done()
		})
	})
}
