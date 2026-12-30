package schedule

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// A window written as a wall-clock time starts at that time on the day the
// clocks change, in both directions.
func TestDailyWindowKeepsItsWallClockOnDSTDays(t *testing.T) {
	for _, c := range []struct {
		zone  string
		day   [3]int
		start int // minutes after midnight
	}{
		{"America/New_York", [3]int{2026, 3, 8}, 3 * 60},  // 02:00 -> 03:00
		{"America/New_York", [3]int{2026, 11, 1}, 3 * 60}, // 02:00 -> 01:00
		{"Europe/Berlin", [3]int{2026, 3, 29}, 4 * 60},    // 02:00 -> 03:00
		{"Europe/Berlin", [3]int{2026, 10, 25}, 4 * 60},   // 03:00 -> 02:00
		{"Australia/Sydney", [3]int{2026, 10, 4}, 4 * 60}, // 02:00 -> 03:00
		{"Australia/Sydney", [3]int{2026, 4, 5}, 4 * 60},  // 03:00 -> 02:00
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Skip("no zone data")
		}
		s := Spec{Daily: true, Start: c.start, Duration: time.Hour}
		y, m, d := c.day[0], time.Month(c.day[1]), c.day[2]
		want := time.Date(y, m, d, c.start/60, c.start%60, 0, 0, loc)
		if st, _, ok := s.Active(want.Add(30*time.Minute), loc); !ok || !st.Equal(want) {
			t.Errorf("%s %v: not active half an hour in (start %v, want %v)", c.zone, c.day, st, want)
		}
		if next, ok := s.Next(time.Date(y, m, d, 0, 0, 0, 0, loc).Add(time.Minute), loc); !ok || !next.Equal(want) {
			t.Errorf("%s %v: next start %v, want %v", c.zone, c.day, next, want)
		}
	}
}

// A cron window is open when Next says it starts, also on the days the
// clocks change: a time the clock skips comes an hour later, one it passes
// twice opens one window. every=day has the same hours.
func TestCronWindowOnDSTDays(t *testing.T) {
	for _, c := range []struct {
		zone, cron string
		day        [3]int
		starts     []string // UTC
	}{
		{"Europe/Berlin", "0 2 * * *", [3]int{2027, 3, 28}, []string{"01:00"}},   // 02:00 is skipped: 03:00
		{"Europe/Berlin", "30 2 * * 0", [3]int{2027, 3, 28}, []string{"01:30"}},  // 03:30
		{"Europe/Berlin", "0 4 * * *", [3]int{2027, 3, 28}, []string{"02:00"}},   // as ever
		{"Europe/Berlin", "30 2 * * *", [3]int{2026, 10, 25}, []string{"00:30"}}, // twice on the clock, once a window
		{"Europe/Berlin", "0 0,2,3 * * *", [3]int{2026, 10, 25}, []string{"22:00", "00:00", "02:00"}},
		{"America/New_York", "0 2 * * *", [3]int{2026, 3, 8}, []string{"07:00"}},
		{"Asia/Tokyo", "30 2 * * *", [3]int{2026, 10, 25}, []string{"17:30"}},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Skip("no zone data")
		}
		cron, err := ParseCron(c.cron)
		if err != nil {
			t.Fatal(err)
		}
		s := Spec{Cron: cron, Duration: 20 * time.Minute}
		from := time.Date(c.day[0], time.Month(c.day[1]), c.day[2], 0, 0, 0, 0, loc)
		to := time.Date(c.day[0], time.Month(c.day[1]), c.day[2]+1, 0, 0, 0, 0, loc)
		var next, open []string
		for at := from; ; {
			n, ok := s.Next(at, loc)
			if !ok || !n.Before(to) {
				break
			}
			next = append(next, n.UTC().Format("15:04"))
			at = n.Add(time.Minute)
		}
		var last time.Time
		for at := from; at.Before(to); at = at.Add(time.Minute) {
			st, end, ok := s.Active(at, loc)
			if ok && !st.Equal(last) {
				open = append(open, st.UTC().Format("15:04"))
				last = st
			}
			if ok && (at.Before(st) || !at.Before(end) || end.Sub(st) != s.Duration) {
				t.Fatalf("%s %s at %v: open from %v to %v", c.zone, c.cron, at, st, end)
			}
		}
		if len(c.starts) == 1 { // the same time as every=day
			var h, m int
			if _, err := fmt.Sscanf(c.cron, "%d %d", &m, &h); err != nil {
				t.Fatal(err)
			}
			if st, ok := (Spec{Daily: true, Start: h*60 + m, Duration: time.Hour}).Next(from, loc); !ok || st.UTC().Format("15:04") != c.starts[0] {
				t.Errorf("%s every=day at %d:%02d on %v starts at %v, want %s", c.zone, h, m, c.day, st.UTC(), c.starts[0])
			}
		}
		if !slices.Equal(next, c.starts) || !slices.Equal(open, c.starts) {
			t.Errorf("%s %q on %v: next %v, open %v, want %v", c.zone, c.cron, c.day, next, open, c.starts)
		}
	}
}

// An expression for every hour goes by the hours that pass: the repeated one
// has its window too.
func TestHourlyCronWindowOnDSTDays(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no zone data")
	}
	cron, _ := ParseCron("15 * * * *")
	s := Spec{Cron: cron, Duration: 5 * time.Minute}
	for _, c := range []struct {
		day   time.Time
		hours int
	}{{time.Date(2026, 10, 25, 0, 0, 0, 0, loc), 25}, {time.Date(2027, 3, 28, 0, 0, 0, 0, loc), 23}, {time.Date(2027, 4, 1, 0, 0, 0, 0, loc), 24}} {
		n := 0
		for at := c.day; at.Before(c.day.AddDate(0, 0, 1)); at = at.Add(time.Minute) {
			next, _ := s.Next(at, loc)
			if st, _, ok := s.Active(at, loc); ok && st.Equal(at) {
				n++
				if !next.Equal(at) {
					t.Errorf("%v: open, but the next is %v", at, next)
				}
			}
		}
		if n != c.hours {
			t.Errorf("%v: %d windows, want %d", c.day, n, c.hours)
		}
	}
}
