package domain

import "time"

// Clock abstracts time so that services and background tasks can be tested
// deterministically without sleeping.
type Clock interface {
	Now() time.Time
}

// SystemClock returns the real wall-clock time in UTC.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now().UTC() }

// FixedClock returns a frozen instant that tests can advance manually.
type FixedClock struct {
	T time.Time
}

func (c FixedClock) Now() time.Time { return c.T }

// Advance moves the fixed clock forward by d. Tests use this to simulate the
// passage of deadlines without blocking.
func (c *FixedClock) Advance(d time.Duration) { c.T = c.T.Add(d) }

// NewFixedClock creates a FixedClock at the given instant.
func NewFixedClock(t time.Time) *FixedClock { return &FixedClock{T: t.UTC()} }
