package calendar_test

import (
	"os"
	"testing"
	"time"

	"github.com/manupedreira/fehu/internal/calendar"
	"github.com/manupedreira/fehu/internal/data"
)

var _ data.MarketCalendar = (*calendar.Calendar)(nil)

func utc(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, time.UTC)
}

func TestSessions(t *testing.T) {
	c, err := calendar.New()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		exchange string
		at       time.Time
		want     bool
	}{
		{"Xetra Tuesday morning", "XETRA", utc(2026, 12, 1, 9, 0), true}, // 10:00 Berlin
		{"Xetra before open", "XETRA", utc(2026, 12, 1, 7, 30), false},   // 08:30
		{"Xetra after close", "XETRA", utc(2026, 12, 1, 16, 30), false},  // 17:30 exactly
		{"Xetra Good Friday 2026", "XETRA", utc(2026, 4, 3, 10, 0), false},
		{"Madrid Easter Monday 2026", "MC", utc(2026, 4, 6, 10, 0), false},
		{"Paris Christmas Eve opens", "PA", utc(2026, 12, 24, 10, 0), true},
		{"Madrid Christmas Eve closed", "MC", utc(2026, 12, 24, 10, 0), false},
		{"Saturday", "AS", utc(2026, 12, 5, 10, 0), false},
		{"Lisbon opens 08:00 local", "LS", utc(2026, 12, 1, 8, 0), true},
		{"London summer bank holiday 2026", "LSE", utc(2026, 8, 31, 10, 0), false},
		{"London Boxing Day 2026 moves to Monday", "LSE", utc(2026, 12, 28, 10, 0), false},
		{"US summer open 09:30 EDT", "US", utc(2026, 7, 1, 13, 30), true},
		{"US summer before open", "US", utc(2026, 7, 1, 13, 29), false},
		{"US winter open 09:30 EST", "US", utc(2026, 12, 1, 14, 30), true},
		{"US Thanksgiving 2026", "US", utc(2026, 11, 26, 16, 0), false},
		{"US July 4 2026 observed Friday 3rd", "US", utc(2026, 7, 3, 16, 0), false},
		{"unknown exchange", "ZZ", utc(2026, 12, 1, 10, 0), false},
	}
	for _, tc := range cases {
		if got := c.IsOpen(tc.exchange, tc.at); got != tc.want {
			t.Errorf("%s: IsOpen=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestNextOpen(t *testing.T) {
	c, _ := calendar.New()
	// Friday evening: next Xetra session is Monday 09:00 Berlin (08:00 UTC).
	if got, want := c.NextOpen("XETRA", utc(2026, 12, 4, 20, 0)), utc(2026, 12, 7, 8, 0); !got.Equal(want) {
		t.Errorf("weekend: got %s want %s", got, want)
	}
	// Before open on a trading day: same day.
	if got, want := c.NextOpen("XETRA", utc(2026, 12, 1, 6, 0)), utc(2026, 12, 1, 8, 0); !got.Equal(want) {
		t.Errorf("same day: got %s want %s", got, want)
	}
	// Over Easter 2026: Thursday evening skips Good Friday and Easter Monday.
	if got, want := c.NextOpen("PA", utc(2026, 4, 2, 20, 0)), utc(2026, 4, 7, 7, 0); !got.Equal(want) {
		t.Errorf("easter: got %s want %s", got, want)
	}
	// US across the March DST change keeps 09:30 local.
	if got, want := c.NextOpen("US", utc(2026, 3, 6, 22, 0)), utc(2026, 3, 9, 13, 30); !got.Equal(want) {
		t.Errorf("dst: got %s want %s", got, want)
	}
	if !c.NextOpen("ZZ", utc(2026, 12, 1, 0, 0)).IsZero() {
		t.Error("unknown exchange should give zero time")
	}
}

func TestOverrides(t *testing.T) {
	c, _ := calendar.New()
	err := c.Apply(calendar.Overrides{
		Closures:    []calendar.Day{{Exchange: "US", Date: "2026-12-01"}},
		Openings:    []calendar.Day{{Exchange: "XETRA", Date: "2026-12-26"}},
		EarlyCloses: []calendar.EarlyClose{{Exchange: "PA", Date: "2026-12-24", Close: "14:00"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.IsOpen("US", utc(2026, 12, 1, 15, 0)) {
		t.Error("closure ignored")
	}
	if !c.IsOpen("XETRA", utc(2026, 12, 26, 10, 0)) {
		t.Error("forced opening ignored")
	}
	if !c.IsOpen("PA", utc(2026, 12, 24, 12, 59)) || c.IsOpen("PA", utc(2026, 12, 24, 13, 0)) {
		t.Error("early close ignored") // 14:00 Paris = 13:00 UTC
	}
	if err := c.Apply(calendar.Overrides{Closures: []calendar.Day{{Exchange: "ZZ", Date: "2026-12-01"}}}); err == nil {
		t.Error("unknown exchange accepted")
	}
	if err := c.Apply(calendar.Overrides{Closures: []calendar.Day{{Exchange: "US", Date: "soon"}}}); err == nil {
		t.Error("bad date accepted")
	}
}

func TestLoadOverrides(t *testing.T) {
	missing, err := calendar.LoadOverrides(t.TempDir() + "/none.json")
	if err != nil || len(missing.Closures) != 0 {
		t.Errorf("missing file: %+v %v", missing, err)
	}
	path := t.TempDir() + "/calendar.json"
	os.WriteFile(path, []byte(`{"Closures":[{"Exchange":"US","Date":"2026-01-09"}]}`), 0o600)
	o, err := calendar.LoadOverrides(path)
	if err != nil || len(o.Closures) != 1 {
		t.Errorf("load: %+v %v", o, err)
	}
	os.WriteFile(path, []byte(`{"Typo":[]}`), 0o600)
	if _, err := calendar.LoadOverrides(path); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestConcurrentUse(t *testing.T) {
	c, _ := calendar.New()
	done := make(chan bool)
	for i := 0; i < 8; i++ {
		go func(i int) {
			for y := 2020; y < 2040; y++ {
				c.IsOpen("US", utc(y, 6, 1+i, 15, 0))
				c.NextOpen("LSE", utc(y, 12, 20, 0, 0))
			}
			done <- true
		}(i)
	}
	for i := 0; i < 8; i++ {
		<-done
	}
}
