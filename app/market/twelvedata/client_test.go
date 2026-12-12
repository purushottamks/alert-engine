package twelvedata

import (
	"testing"
	"time"
)

func TestLimiterSpendsPerCalendarMinute(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 30, 0, time.UTC)
	l := NewLimiter(2)
	l.now = func() time.Time { return now }

	for range 2 {
		if l.reserve() != 0 {
			t.Fatal("the budget was not available")
		}
	}
	if wait := l.reserve(); wait <= 29*time.Second || wait > 31*time.Second {
		t.Fatalf("wait %v, want the rest of the minute", wait)
	}
	now = now.Add(31 * time.Second)
	if l.reserve() != 0 {
		t.Fatal("the next minute did not refill the budget")
	}
	l.Exhaust()
	if l.reserve() == 0 {
		t.Fatal("a 429 did not use up the minute")
	}
}
