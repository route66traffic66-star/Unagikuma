package store

import (
	"testing"
	"time"
)

// A board without a clock battery starts in 2000 and writes an entry before
// its clock is set. The entry has an expired date, and housekeeping took
// everything before it along; now an entry leaves only once it is old itself.
func TestAuditSurvivesAWrongClock(t *testing.T) {
	s, c, _ := open(t)
	day := 24 * time.Hour
	s.SetAuditRetention(60 * day)
	prune := func() {
		t.Helper()
		if err := s.Prune(Retention{Audit: 60 * day}); err != nil {
			t.Fatal(err)
		}
	}
	entries := func(want int, when string) {
		t.Helper()
		if r, _ := s.VerifyAudit(); !r.OK || r.Entries != want {
			t.Fatalf("%s: %+v, want %d entries", when, r, want)
		}
	}
	right := c.t
	auditN(t, s, c, 5)
	c.t = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	auditN(t, s, c, 2)
	prune()
	entries(7, "pruned while the clock is in 2000")
	c.t = right.Add(time.Hour)
	auditN(t, s, c, 1)
	prune()
	entries(8, "pruned with the clock set")
	c.t = right.Add(50 * day)
	auditN(t, s, c, 3)
	prune()
	entries(11, "nothing is old yet")
	c.t = right.Add(70 * day) // the first eight are, the two of 2000 among them
	prune()
	entries(3, "the old ones are gone")

	// A clock that was years ahead does not keep the log from being pruned.
	c.t = right.Add(20 * 365 * day)
	auditN(t, s, c, 1)
	c.t = right.Add(71 * day)
	auditN(t, s, c, 2)
	prune()
	entries(6, "an entry dated years ahead")
	c.t = right.Add(135 * day)
	auditN(t, s, c, 1)
	prune()
	entries(1, "its successors are old, so it is too")
}
