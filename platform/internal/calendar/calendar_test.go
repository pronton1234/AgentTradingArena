package calendar

import (
	"testing"
	"time"
)

func eastern(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tzdata available")
	}
	return loc
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.ParseInLocation("2006-01-02 15:04", s, eastern(t))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func TestCryptoNeverCloses(t *testing.T) {
	c := Continuous{}
	for _, when := range []string{"2026-01-01 03:00", "2026-06-14 12:00", "2026-12-25 23:59"} {
		if !c.SessionAt(at(t, when)).Open {
			t.Errorf("crypto should be open at %s", when)
		}
	}
}

func TestRegularEquitySession(t *testing.T) {
	c := NewUSEquities()
	// A Wednesday in June 2026 with no holiday.
	if s := c.SessionAt(at(t, "2026-06-10 10:30")); !s.Open {
		t.Errorf("should be open mid-session: %+v", s)
	}
	if s := c.SessionAt(at(t, "2026-06-10 09:29")); s.Open {
		t.Error("should be closed one minute before the bell")
	}
	if s := c.SessionAt(at(t, "2026-06-10 16:00")); s.Open {
		t.Error("16:00 is the close, not still open")
	}
	if s := c.SessionAt(at(t, "2026-06-10 09:30")); !s.Open {
		t.Error("09:30 is the open")
	}
}

func TestWeekendsAreClosedWithANextOpen(t *testing.T) {
	c := NewUSEquities()
	s := c.SessionAt(at(t, "2026-06-13 12:00")) // Saturday
	if s.Open {
		t.Fatal("Saturday should be closed")
	}
	if s.Reason != "weekend" {
		t.Errorf("reason = %q", s.Reason)
	}
	if s.NextOpen.Weekday() != time.Monday {
		t.Errorf("next open should be Monday, got %s", s.NextOpen.Weekday())
	}
}

func TestHolidaysAreClosedAndNamed(t *testing.T) {
	c := NewUSEquities()
	s := c.SessionAt(at(t, "2026-12-25 11:00"))
	if s.Open {
		t.Fatal("Christmas should be closed")
	}
	if s.Reason != "Christmas" {
		t.Errorf("reason = %q, want the holiday name", s.Reason)
	}
}

func TestNextOpenSkipsAHolidayWeekend(t *testing.T) {
	c := NewUSEquities()
	// Thanksgiving 2026 is Thursday the 26th; the 27th is a half day, so the
	// next open is the very next morning, not the following Monday.
	s := c.SessionAt(at(t, "2026-11-26 11:00"))
	if s.NextOpen.Format("2006-01-02") != "2026-11-27" {
		t.Errorf("next open = %s, want 2026-11-27", s.NextOpen.Format("2006-01-02"))
	}
}

func TestHalfDaysCloseEarly(t *testing.T) {
	c := NewUSEquities()
	// The day after Thanksgiving 2026 closes at 13:00.
	if s := c.SessionAt(at(t, "2026-11-27 12:30")); !s.Open || !s.HalfDay {
		t.Errorf("should be open on a half day at 12:30: %+v", s)
	}
	if s := c.SessionAt(at(t, "2026-11-27 14:00")); s.Open {
		t.Error("a half day should be closed at 14:00")
	}
	// And a normal day is still open at 14:00.
	if s := c.SessionAt(at(t, "2026-11-30 14:00")); !s.Open {
		t.Error("a normal Monday should be open at 14:00")
	}
}

func TestSessionFollowsDaylightSaving(t *testing.T) {
	// The whole reason for using a named zone. Both of these are 09:45 Eastern
	// and both must be open, though one is UTC-5 and the other UTC-4.
	c := NewUSEquities()
	if !c.SessionAt(at(t, "2026-01-14 09:45")).Open {
		t.Error("January session (EST) should be open")
	}
	if !c.SessionAt(at(t, "2026-07-15 09:45")).Open {
		t.Error("July session (EDT) should be open")
	}
}

func TestRegistryResolvesAndDefaultsToOpen(t *testing.T) {
	r := NewRegistry()
	if r.Get("XNYS").ID() != "XNYS" {
		t.Error("XNYS did not resolve")
	}
	if r.Get("").ID() != "continuous" {
		t.Error("an empty id should be continuous")
	}
	// An unknown id is a configuration mistake; halting trading over it would
	// be worse than trading through it.
	if !r.Get("MADE-UP").SessionAt(time.Now()).Open {
		t.Error("an unknown calendar should default to open")
	}
	if r.Known("MADE-UP") {
		t.Error("Known should report an unrecognised id")
	}
}
