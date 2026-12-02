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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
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

	mu     sync.Mutex
	closed map[time.Time]bool
	forced map[time.Time]bool
	early  map[time.Time][2]int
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
		e.closed, e.forced, e.early = map[time.Time]bool{}, map[time.Time]bool{}, map[time.Time][2]int{}
		c.exchanges[code] = e
	}
	return c, nil
}

func (e *exchange) tradingDay(year int, month time.Month, day int) bool {
	date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed[date] {
		return false
	}
	if e.forced[date] {
		return true
	}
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

func (e *exchange) closeAt(year int, month time.Month, day int) [2]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if hm, ok := e.early[time.Date(year, month, day, 0, 0, 0, 0, time.UTC)]; ok {
		return hm
	}
	return e.close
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
	return !local.Before(e.at(y, m, d, e.open)) && local.Before(e.at(y, m, d, e.closeAt(y, m, d)))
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

// Overrides are the user's corrections to the built-in rules, loaded from an
// optional calendar.json. Dates are local dates of the exchange (YYYY-MM-DD).
type Overrides struct {
	// Closures are days the exchange is closed although the rules say open.
	Closures []Day
	// Openings are days the exchange is open although the rules say closed.
	Openings []Day
	// EarlyCloses are shortened sessions; Close is a local "HH:MM".
	EarlyCloses []EarlyClose
}

type Day struct {
	Exchange string
	Date     string
}

type EarlyClose struct {
	Exchange string
	Date     string
	Close    string
}

// LoadOverrides reads an overrides file. A missing file means no overrides.
func LoadOverrides(path string) (Overrides, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Overrides{}, nil
	}
	if err != nil {
		return Overrides{}, fmt.Errorf("read calendar overrides: %w", err)
	}
	var o Overrides
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&o); err != nil {
		return Overrides{}, fmt.Errorf("parse calendar overrides: %w", err)
	}
	return o, nil
}

// Apply adds the overrides. It is safe to call while the calendar is in use.
func (c *Calendar) Apply(o Overrides) error {
	target := func(code, text string) (*exchange, time.Time, error) {
		e, ok := c.exchanges[code]
		if !ok {
			return nil, time.Time{}, fmt.Errorf("calendar override: unknown exchange %q", code)
		}
		d, err := time.Parse("2006-01-02", text)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("calendar override: bad date %q", text)
		}
		return e, d, nil
	}
	for _, day := range o.Closures {
		e, d, err := target(day.Exchange, day.Date)
		if err != nil {
			return err
		}
		e.mu.Lock()
		e.closed[d] = true
		e.mu.Unlock()
	}
	for _, day := range o.Openings {
		e, d, err := target(day.Exchange, day.Date)
		if err != nil {
			return err
		}
		e.mu.Lock()
		delete(e.closed, d)
		e.forced[d] = true
		e.mu.Unlock()
	}
	for _, early := range o.EarlyCloses {
		e, d, err := target(early.Exchange, early.Date)
		if err != nil {
			return err
		}
		t, err := time.Parse("15:04", early.Close)
		if err != nil {
			return fmt.Errorf("calendar override: bad time %q", early.Close)
		}
		e.mu.Lock()
		e.early[d] = [2]int{t.Hour(), t.Minute()}
		e.mu.Unlock()
	}
	return nil
}
