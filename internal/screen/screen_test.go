package screen_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/configtest"
	"github.com/manupedreira/fehu/internal/data"
	"github.com/manupedreira/fehu/internal/screen"
	"github.com/manupedreira/fehu/internal/universe"
)

// series builds n daily bars growing at drift per day with a zig-zag of the
// given amplitude, which sets the volatility.
func series(n int, start, drift, amplitude float64, volume int64) []data.Bar {
	bars := make([]data.Bar, n)
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range bars {
		wiggle := amplitude
		if i%2 == 1 {
			wiggle = -amplitude
		}
		price := start * math.Pow(1+drift, float64(i)) * (1 + wiggle)
		bars[i] = data.Bar{Date: day.AddDate(0, 0, i), Close: decimal.NewFromFloat(price), Volume: volume}
	}
	return bars
}

type fakeHistory struct {
	data.MarketDataProvider
	bars map[string][]data.Bar
}

func (f fakeHistory) History(_ context.Context, id string, _, _ time.Time) ([]data.Bar, error) {
	b, ok := f.bars[id]
	if !ok {
		return nil, data.ErrNotFound
	}
	return b, nil
}

func inst(id, country, sector string) universe.Instrument {
	return universe.Instrument{ID: id, ISIN: "ISIN-" + id, Country: country, Sector: sector,
		Exchange: "MC", Currency: "EUR", Type: universe.Stock}
}

func TestMeasure(t *testing.T) {
	m, err := screen.Measure(inst("A.MC", "ES", "Banks"), series(260, 100, 0.001, 0.002, 1000))
	if err != nil {
		t.Fatal(err)
	}
	if m.RiskClass < 1 || m.VolatilityPct <= 0 || m.Return12MPct <= 20 || m.Return1MPct <= 0 || m.MomentumPct <= 0 {
		t.Errorf("unexpected metrics: %+v", m)
	}
	if m.MaxDrawdownPct <= 0 || m.MaxDrawdownPct > 2 {
		t.Errorf("drawdown %v should only reflect the zig-zag", m.MaxDrawdownPct)
	}
	if _, err := screen.Measure(inst("B.MC", "ES", ""), series(30, 100, 0, 0.01, 1)); err == nil {
		t.Error("short history should fail")
	}
}

func TestRunRanksFiltersAndExcludes(t *testing.T) {
	cfg := configtest.Standard()
	cfg.Agent.MinCandidates, cfg.Agent.MaxCandidates = 2, 10
	cfg.Screen.MaxRiskClass = 4
	cfg.Screen.MinDailyTradedValue = 1000

	provider := fakeHistory{bars: map[string][]data.Bar{
		"WIN.MC":   series(260, 100, 0.002, 0.003, 100000),
		"FLAT.MC":  series(260, 100, 0, 0.003, 100000),
		"WILD.MC":  series(260, 100, 0.002, 0.08, 100000), // very volatile: class above 4
		"THIN.MC":  series(260, 100, 0.002, 0.003, 1),     // not liquid
		"SHORT.MC": series(50, 100, 0.002, 0.003, 100000),
	}}
	s := screen.Screener{History: provider, Config: cfg}
	ids := []string{"WIN.MC", "FLAT.MC", "WILD.MC", "THIN.MC", "SHORT.MC", "GONE.MC"}
	var instruments []universe.Instrument
	for _, id := range ids {
		instruments = append(instruments, inst(id, "ES", id))
	}
	result, err := s.Run(context.Background(), instruments, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Candidates) != 2 || result.Candidates[0].Instrument.ID != "WIN.MC" || result.Short {
		t.Fatalf("candidates: %+v short=%v", result.Candidates, result.Short)
	}
	reasons := map[string]string{}
	for _, e := range result.Excluded {
		reasons[e.InstrumentID] = e.Reason
	}
	for _, id := range []string{"WILD.MC", "THIN.MC", "SHORT.MC", "GONE.MC"} {
		if reasons[id] == "" {
			t.Errorf("%s should be excluded with a reason", id)
		}
	}
}

func TestRunAppliesUniverseFilterAndShortfall(t *testing.T) {
	cfg := configtest.Standard()
	cfg.Agent.MinCandidates, cfg.Agent.MaxCandidates = 3, 10
	provider := fakeHistory{bars: map[string][]data.Bar{"A.MC": series(260, 100, 0.001, 0.003, 10), "B.MC": series(260, 100, 0.001, 0.003, 10)}}
	filter := universe.Filter{DenyISINs: []string{"ISIN-B.MC"}}
	s := screen.Screener{History: provider, Config: cfg, Filter: filter}
	result, err := s.Run(context.Background(), []universe.Instrument{inst("A.MC", "ES", ""), inst("B.MC", "ES", "")}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Candidates) != 1 || !result.Short {
		t.Errorf("want 1 candidate and Short, got %d short=%v", len(result.Candidates), result.Short)
	}
	if _, err := s.Run(context.Background(), nil, time.Now()); !errors.Is(err, screen.ErrNoInstruments) {
		t.Errorf("empty universe: %v", err)
	}
}

func TestDiversificationCaps(t *testing.T) {
	cfg := configtest.Standard()
	cfg.Agent.MinCandidates, cfg.Agent.MaxCandidates = 1, 4
	cfg.Screen.MaxSharePerCountryPct = 50 // at most 2 of 4
	bars := map[string][]data.Bar{}
	var instruments []universe.Instrument
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("S%d.MC", i)
		country := "ES"
		if i >= 4 {
			country = "FR"
		}
		bars[id] = series(260, 100, 0.002-0.0002*float64(i), 0.003, 100) // ES ranks first
		instruments = append(instruments, inst(id, country, fmt.Sprintf("sector%d", i)))
	}
	s := screen.Screener{History: fakeHistory{bars: bars}, Config: cfg}
	result, err := s.Run(context.Background(), instruments, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, c := range result.Candidates {
		counts[c.Instrument.Country]++
	}
	// Six instruments, limit 4, cap 50% = 2 per country: the four ES that rank
	// first are cut to 2 and the two FR fill the rest.
	if len(result.Candidates) != 4 || counts["ES"] != 2 || counts["FR"] != 2 {
		t.Errorf("caps not applied: %v (%d candidates)", counts, len(result.Candidates))
	}
}

func TestScoreIsDeterministic(t *testing.T) {
	cfg := configtest.Standard()
	bars := map[string][]data.Bar{"A.MC": series(260, 100, 0.001, 0.003, 10), "B.MC": series(260, 100, 0.001, 0.003, 10)}
	s := screen.Screener{History: fakeHistory{bars: bars}, Config: cfg}
	in := []universe.Instrument{inst("B.MC", "ES", ""), inst("A.MC", "ES", "")}
	first, _ := s.Run(context.Background(), in, time.Now())
	second, _ := s.Run(context.Background(), in, time.Now())
	for i := range first.Candidates {
		if first.Candidates[i].Instrument.ID != second.Candidates[i].Instrument.ID {
			t.Fatal("order must be stable for ties")
		}
	}
}
