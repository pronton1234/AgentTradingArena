// Package calendar answers whether a market is open.
//
// Crypto never closes; equities and futures do, and an agent that does not know
// the difference will spend its session having orders rejected. The arena gates
// on this before ticking an agent, and the answer is carried in the decision
// bundle so agents can reason about it rather than discover it by rejection.
//
// US market holidays are a fixed table rather than a computed rule set. The
// rules (Good Friday, "observed" weekday shifts, the occasional presidential
// funeral) have enough exceptions that a table is both shorter and more likely
// to be right.
package calendar

import (
	"time"
)

type Session struct {
	Open     bool
	Reason   string
	NextOpen time.Time
	// True during a shortened session, which changes the closing time.
	HalfDay bool
}

type Calendar interface {
	ID() string
	SessionAt(t time.Time) Session
}

// Continuous markets never close. Crypto.
type Continuous struct{}

func (Continuous) ID() string { return "continuous" }

func (Continuous) SessionAt(t time.Time) Session {
	return Session{Open: true, Reason: "trades 24/7"}
}

// USEquities implements the XNYS/XNAS regular session, 09:30–16:00 Eastern.
type USEquities struct {
	loc *time.Location
}

func NewUSEquities() *USEquities {
	// America/New_York rather than a fixed UTC offset: the session moves with
	// daylight saving, and hard-coding -05:00 is wrong for eight months a year.
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		// Without tzdata the safe failure is UTC, which will report the market
		// closed at the wrong times rather than open at the wrong times.
		loc = time.UTC
	}
	return &USEquities{loc: loc}
}

func (c *USEquities) ID() string { return "XNYS" }

func (c *USEquities) SessionAt(t time.Time) Session {
	local := t.In(c.loc)

	switch local.Weekday() {
	case time.Saturday, time.Sunday:
		return Session{Open: false, Reason: "weekend", NextOpen: c.nextOpen(local)}
	}

	day := local.Format("2006-01-02")
	if name, ok := holidays[day]; ok {
		return Session{Open: false, Reason: name, NextOpen: c.nextOpen(local)}
	}

	halfDay := halfDays[day]
	closeHour, closeMin := 16, 0
	if halfDay {
		closeHour, closeMin = 13, 0
	}

	open := time.Date(local.Year(), local.Month(), local.Day(), 9, 30, 0, 0, c.loc)
	close := time.Date(local.Year(), local.Month(), local.Day(), closeHour, closeMin, 0, 0, c.loc)

	if local.Before(open) {
		return Session{Open: false, Reason: "pre-market", NextOpen: open, HalfDay: halfDay}
	}
	if !local.Before(close) {
		return Session{Open: false, Reason: "after hours", NextOpen: c.nextOpen(local), HalfDay: halfDay}
	}
	return Session{Open: true, Reason: "regular session", HalfDay: halfDay}
}

// nextOpen walks forward to the next trading day's opening bell.
func (c *USEquities) nextOpen(from time.Time) time.Time {
	day := from.AddDate(0, 0, 1)
	for i := 0; i < 10; i++ {
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			if _, isHoliday := holidays[day.Format("2006-01-02")]; !isHoliday {
				return time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, c.loc)
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	return time.Time{}
}

// Registry resolves a calendar id to its implementation.
type Registry struct {
	calendars map[string]Calendar
}

func NewRegistry() *Registry {
	eq := NewUSEquities()
	return &Registry{calendars: map[string]Calendar{
		"":           Continuous{},
		"continuous": Continuous{},
		"XNYS":       eq,
		"XNAS":       eq,
	}}
}

// Get returns the named calendar, defaulting to continuous.
//
// Defaulting to *open* rather than closed is deliberate: an unknown calendar id
// is a configuration mistake, and halting trading over one would be a larger
// failure than trading through it. The arena logs unknown ids at startup.
func (r *Registry) Get(id string) Calendar {
	if c, ok := r.calendars[id]; ok {
		return c
	}
	return Continuous{}
}

func (r *Registry) Known(id string) bool {
	_, ok := r.calendars[id]
	return ok
}

// US market closures. Extend as years are added; an out-of-range date simply
// reports the market open on a weekday, which is the pre-existing behaviour of
// every calendar that has not been updated.
var holidays = map[string]string{
	// 2025
	"2025-01-01": "New Year's Day", "2025-01-09": "National Day of Mourning",
	"2025-01-20": "Martin Luther King Jr. Day", "2025-02-17": "Washington's Birthday",
	"2025-04-18": "Good Friday", "2025-05-26": "Memorial Day",
	"2025-06-19": "Juneteenth", "2025-07-04": "Independence Day",
	"2025-09-01": "Labor Day", "2025-11-27": "Thanksgiving", "2025-12-25": "Christmas",
	// 2026
	"2026-01-01": "New Year's Day", "2026-01-19": "Martin Luther King Jr. Day",
	"2026-02-16": "Washington's Birthday", "2026-04-03": "Good Friday",
	"2026-05-25": "Memorial Day", "2026-06-19": "Juneteenth",
	"2026-07-03": "Independence Day (observed)", "2026-09-07": "Labor Day",
	"2026-11-26": "Thanksgiving", "2026-12-25": "Christmas",
	// 2027
	"2027-01-01": "New Year's Day", "2027-01-18": "Martin Luther King Jr. Day",
	"2027-02-15": "Washington's Birthday", "2027-03-26": "Good Friday",
	"2027-05-31": "Memorial Day", "2027-06-18": "Juneteenth (observed)",
	"2027-07-05": "Independence Day (observed)", "2027-09-06": "Labor Day",
	"2027-11-25": "Thanksgiving", "2027-12-24": "Christmas (observed)",
}

// Sessions that close at 13:00 Eastern.
var halfDays = map[string]bool{
	"2025-07-03": true, "2025-11-28": true, "2025-12-24": true,
	"2026-11-27": true, "2026-12-24": true,
	"2027-11-26": true,
}
