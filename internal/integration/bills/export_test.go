package bills

import "time"

// SetClock lets a test say what time it is.
func SetClock(s *Syncer, now func() time.Time) { s.now = now }
