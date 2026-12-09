package sources

import (
	"testing"
	"time"
)

func setLocalZone(t *testing.T, z *time.Location) {
	t.Helper()
	prev := localZoneOverride.Swap(z)
	t.Cleanup(func() { localZoneOverride.Store(prev) })
}

func TestZoneTestsDoNotRaceBackgroundTimers(t *testing.T) {
	stop := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		tkr := time.NewTicker(time.Millisecond)
		defer tkr.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tkr.C:
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-exited
	})

	t.Run("notes_architecture", TestArchitectureNamesTheZoneNotesAreGroupedIn)
	t.Run("notes_bucket_day", TestNoteBucketFollowsTheReadersDay)
	t.Run("aider_header_wall_time", TestAiderHeaderReadsAsLocalWallTime)
}
