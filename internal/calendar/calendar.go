// Package calendar knows when each supported exchange is open. It is
// rule-based (no network): weekends, public holidays computed per year, and
// regular trading hours in the exchange's own time zone.
//
// Not modelled: half-day sessions (for example 24 and 31 December on Euronext
// or the day after US Thanksgiving) and unscheduled closures. On those days
// IsOpen can answer true after the real early close. Providers' own quotes
// stay the final word on whether a price is fresh.
package calendar

import (
	"fmt"
	"time"
	_ "time/tzdata" // exchange zones must resolve on machines without a zone database (Windows)
)

type exchange struct {
	zone       string
	open       [2]int // hour, minute local
	close      [2]int
	holidays   func(year int) map[time.Time]bool
	loc        *time.Location
	cache      map[int]map[time.Time]bool
	registered string
}

// Calendar implements data.MarketCalendar.
type Calendar struct {
	exchanges map[string]*exchange
}

// New builds the calendar for the exchange codes fehu supports.
func New() (*Calendar, error) {
	c := &Calendar{exchanges: map[string]*exchange{}}
	defs := map[string]*exchange{
		"MC":    {zone: "Europe/Madrid", open: [2]int{9, 0}, close: [2]int{17, 30}, holidays: euronextLike(true)},
		"XETRA": {zone: "Europe/Berlin", open: [2]int{9, 0}, close: [2]int{17, 30}, holidays: euronextLike(true)},
		"PA":    {zone: "Europe/Paris", open: [2]int{9, 0}, close: [2]int{17, 30}, holidays: euronextLike(false)},
		"AS":    {zone: "Europe/Amsterdam", open: [2]int{9, 0}, close: [2]int{17, 30}, holidays: euronextLike(false)},
		"LS":    {zone: "Europe/Lisbon", open: [2]int{8, 0}, close: [2]int{16, 30}, holidays: euronextLike(false)},
		"MI":    {zone: "Europe/Rome", open: [2]int{9, 0}, close: [2]int{17, 30}, holidays: milan},
		"LSE":   {zone: "Europe/London", open: [2]int{8, 0}, close: [2]int{16, 30}, holidays: london},
		"US":    {zone: "America/New_York", open: [2]int{9, 30}, close: [2]int{16, 0}, holidays: usMarkets},
	}
	for code, e := range defs {
		loc, err := time.LoadLocation(e.zone)
		if err != nil {
			return nil, fmt.Errorf("calendar: load zone %s: %w", e.zone, err)
		}
		e.loc, e.registered, e.cache = loc, code, map[int]map[time.Time]bool{}
		c.exchanges[code] = e
	}
	return c, nil
}

func (e *exchange) tradingDay(year int, month time.Month, day int) bool {
	date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	if wd := date.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return false
	}
	set, ok := e.cache[year]
	if !ok {
		set = e.holidays(year)
		e.cache[year] = set
	}
	return !set[date]
}

func (e *exchange) at(year int, month time.Month, day int, hm [2]int) time.Time {
	return time.Date(year, month, day, hm[0], hm[1], 0, 0, e.loc)
}

// IsOpen reports whether the exchange is in its regular session at the instant.
// Unknown exchanges are reported closed.
func (c *Calendar) IsOpen(code string, at time.Time) bool {
	e, ok := c.exchanges[code]
	if !ok {
		return false
	}
	local := at.In(e.loc)
	y, m, d := local.Date()
	if !e.tradingDay(y, m, d) {
		return false
	}
	return !local.Before(e.at(y, m, d, e.open)) && local.Before(e.at(y, m, d, e.close))
}

// NextOpen returns the next session start strictly after the instant, or the
// zero time for an unknown exchange.
func (c *Calendar) NextOpen(code string, at time.Time) time.Time {
	e, ok := c.exchanges[code]
	if !ok {
		return time.Time{}
	}
	day := at.In(e.loc)
	for i := 0; i < 21; i++ {
		y, m, d := day.Date()
		if e.tradingDay(y, m, d) {
			if open := e.at(y, m, d, e.open); open.After(at) {
				return open
			}
		}
		day = time.Date(y, m, d+1, 12, 0, 0, 0, e.loc)
	}
	return time.Time{}
}

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// easter returns Easter Sunday (anonymous Gregorian algorithm).
func easter(y int) time.Time {
	a, b, c := y%19, y/100, y%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := (h+l-7*m+114)%31 + 1
	return date(y, time.Month(month), day)
}

// nthWeekday returns the nth (1-based) given weekday of a month.
func nthWeekday(y int, m time.Month, wd time.Weekday, n int) time.Time {
	first := date(y, m, 1)
	offset := (int(wd) - int(first.Weekday()) + 7) % 7
	return first.AddDate(0, 0, offset+7*(n-1))
}

func lastWeekday(y int, m time.Month, wd time.Weekday) time.Time {
	last := date(y, m+1, 1).AddDate(0, 0, -1)
	offset := (int(last.Weekday()) - int(wd) + 7) % 7
	return last.AddDate(0, 0, -offset)
}

// euronextLike: New Year, Good Friday, Easter Monday, 1 May, 25 and 26 December.
// withChristmasEve adds 24 and 31 December, which Xetra and Madrid close.
func euronextLike(withChristmasEve bool) func(int) map[time.Time]bool {
	return func(y int) map[time.Time]bool {
		e := easter(y)
		set := map[time.Time]bool{
			date(y, 1, 1): true, e.AddDate(0, 0, -2): true, e.AddDate(0, 0, 1): true,
			date(y, 5, 1): true, date(y, 12, 25): true, date(y, 12, 26): true,
		}
		if withChristmasEve {
			set[date(y, 12, 24)] = true
			set[date(y, 12, 31)] = true
		}
		return set
	}
}

func milan(y int) map[time.Time]bool {
	set := euronextLike(true)(y)
	set[date(y, 8, 15)] = true
	return set
}

// substitute moves a holiday that falls on a weekend to the next weekday not already taken.
func substitute(d time.Time, taken map[time.Time]bool) time.Time {
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday || taken[d] {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

func london(y int) map[time.Time]bool {
	e := easter(y)
	set := map[time.Time]bool{
		e.AddDate(0, 0, -2): true, e.AddDate(0, 0, 1): true,
		nthWeekday(y, time.May, time.Monday, 1):  true,
		lastWeekday(y, time.May, time.Monday):    true,
		lastWeekday(y, time.August, time.Monday): true,
	}
	set[substitute(date(y, 1, 1), set)] = true
	set[substitute(date(y, 12, 25), set)] = true
	set[substitute(date(y, 12, 26), set)] = true
	return set
}

// usMarkets follows the NYSE calendar. A holiday on Saturday is observed the
// Friday before and one on Sunday the Monday after, except New Year's Day on a
// Saturday, which closes nothing.
func usMarkets(y int) map[time.Time]bool {
	e := easter(y)
	set := map[time.Time]bool{
		nthWeekday(y, time.January, time.Monday, 3):    true,
		nthWeekday(y, time.February, time.Monday, 3):   true,
		e.AddDate(0, 0, -2):                            true,
		lastWeekday(y, time.May, time.Monday):          true,
		nthWeekday(y, time.September, time.Monday, 1):  true,
		nthWeekday(y, time.November, time.Thursday, 4): true,
	}
	observed := func(d time.Time, skipSaturday bool) {
		switch d.Weekday() {
		case time.Saturday:
			if !skipSaturday {
				set[d.AddDate(0, 0, -1)] = true
			}
		case time.Sunday:
			set[d.AddDate(0, 0, 1)] = true
		default:
			set[d] = true
		}
	}
	observed(date(y, 1, 1), true)
	observed(date(y, 6, 19), false)
	observed(date(y, 7, 4), false)
	observed(date(y, 12, 25), false)
	return set
}
