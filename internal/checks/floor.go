package checks

import (
	"time"

	"geopulse/internal/store"
)

// EffectiveInterval clamps the configured re-check interval to the hard floor.
func EffectiveInterval(minutes int) time.Duration {
	if minutes < store.RecheckFloorMinutes {
		minutes = store.RecheckFloorMinutes
	}
	return time.Duration(minutes) * time.Minute
}

// TooSoon reports whether a check last run at lastUnix (0 = never) may not run
// again yet, and when it may.
func TooSoon(lastUnix int64, now time.Time, minutes int) (bool, time.Time) {
	if lastUnix == 0 {
		return false, time.Time{}
	}
	next := time.Unix(lastUnix, 0).Add(EffectiveInterval(minutes))
	return now.Before(next), next
}
