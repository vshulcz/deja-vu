package sources

import (
	"sync/atomic"
	"time"
)

// localZoneOverride lets tests pin the reader's zone without mutating stdlib's
// unsynchronised time.Local while runtime or watchdog timers call time.Now().
var localZoneOverride atomic.Pointer[time.Location]

func localZone() *time.Location {
	if z := localZoneOverride.Load(); z != nil {
		return z
	}
	return time.Local
}
