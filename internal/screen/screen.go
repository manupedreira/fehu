// Package screen reduces the universe to a short list of candidates for the
// manager. It is purely quantitative: it measures each instrument from its
// daily history, drops those that fail the user's limits and ranks the rest.
// It never decides what to buy; it only says what is worth looking at.
package screen

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/config"
	"github.com/manupedreira/fehu/internal/data"
	"github.com/manupedreira/fehu/internal/risk"
	"github.com/manupedreira/fehu/internal/universe"
)

const (
	barsPerMonth = 21
	liquidityLen = 20
)

// Metrics describes one instrument. Returns are percentages. Fields that need
// more history than available are left at zero and flagged in HasSixMonths.
type Metrics struct {
	Instrument     universe.Instrument
	Bars           int
	LastClose      float64
	AsOf           time.Time
	VolatilityPct  float64
	RiskClass      int
	Return1MPct    float64
	Return3MPct    float64
	Return6MPct    float64
	Return12MPct   float64
	MomentumPct    float64 // 12-month return skipping the latest month
	RiskAdjusted   float64 // 12-month return divided by annualised volatility
	MaxDrawdownPct float64 // worst peak-to-trough fall in the window, positive number
	DailyValueEUR  float64 // average traded value over the last 20 sessions, 0 if unknown
	Score          float64 // 0..1, mean percentile of momentum and risk-adjusted return
}

type Exclusion struct {
	InstrumentID string
	Reason       string
}

type Result struct {
	Candidates []Metrics
	Excluded   []Exclusion
	// Short is true when fewer candidates than the configured minimum survived.
	Short bool
}

// Screener holds what the screen needs. FX is optional and is used only to
// express traded value in euros.
type Screener struct {
	History data.MarketDataProvider
	FX      data.FXProvider
	Config  config.Config
	Filter  universe.Filter
}

// Measure computes the metrics of one instrument from its bars (oldest first).
func Measure(inst universe.Instrument, bars []data.Bar) (Metrics, error) {
	closes := make([]float64, 0, len(bars))
	for _, bar := range bars {
		closes = append(closes, bar.Close.InexactFloat64())
	}
	vol, err := risk.AnnualisedVolatilityPct(closes)
	if err != nil {
		return Metrics{}, err
	}
	n := len(closes)
	m := Metrics{
		Instrument:    inst,
		Bars:          n,
		LastClose:     closes[n-1],
		AsOf:          bars[n-1].Date,
		VolatilityPct: vol,
		RiskClass:     risk.Class(vol),
	}
	back := func(months int) float64 {
		i := n - 1 - months*barsPerMonth
		if i < 0 || closes[i] <= 0 {
			return 0
		}
		return (closes[n-1]/closes[i] - 1) * 100
	}
	m.Return1MPct, m.Return3MPct, m.Return6MPct = back(1), back(3), back(6)
	if closes[0] > 0 {
		m.Return12MPct = (closes[n-1]/closes[0] - 1) * 100
		if skip := n - 1 - barsPerMonth; skip > 0 {
			m.MomentumPct = (closes[skip]/closes[0] - 1) * 100
		}
	}
	if vol > 0 {
		m.RiskAdjusted = m.Return12MPct / vol
	}
	peak := closes[0]
	for _, c := range closes {
		peak = math.Max(peak, c)
		if peak > 0 {
			m.MaxDrawdownPct = math.Max(m.MaxDrawdownPct, (peak-c)/peak*100)
		}
	}
	return m, nil
}

// Run measures every instrument allowed by the filter and returns the ranked,
// diversified candidate list. Failures of single instruments are recorded as
// exclusions, never as errors, so one bad ticker cannot stop the weekly screen.
func (s *Screener) Run(ctx context.Context, instruments []universe.Instrument, now time.Time) (Result, error) {
	cfg := s.Config.Screen
	if len(instruments) == 0 {
		return Result{}, ErrNoInstruments
	}
	var result Result
	var eligible []universe.Instrument
	for _, inst := range instruments {
		if err := s.Filter.Check(inst); err != nil {
			result.Excluded = append(result.Excluded, Exclusion{inst.ID, err.Error()})
			continue
		}
		eligible = append(eligible, inst)
	}

	type outcome struct {
		metrics Metrics
		reason  string
		ok      bool
	}
	outcomes := make([]outcome, len(eligible))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < max(cfg.Workers, 1); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				m, reason := s.measure(ctx, eligible[i], now)
				outcomes[i] = outcome{m, reason, reason == ""}
			}
		}()
	}
	for i := range eligible {
		if ctx.Err() != nil {
			break
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	var measured []Metrics
	for i, o := range outcomes {
		if o.ok {
			measured = append(measured, o.metrics)
		} else {
			result.Excluded = append(result.Excluded, Exclusion{eligible[i].ID, o.reason})
		}
	}
	measured = s.applyLimits(measured, &result)
	score(measured)
	result.Candidates = s.diversify(measured)
	result.Short = len(result.Candidates) < s.Config.Agent.MinCandidates
	sort.Slice(result.Excluded, func(i, j int) bool { return result.Excluded[i].InstrumentID < result.Excluded[j].InstrumentID })
	return result, nil
}

func (s *Screener) measure(ctx context.Context, inst universe.Instrument, now time.Time) (Metrics, string) {
	cfg := s.Config.Screen
	from := now.AddDate(0, 0, -cfg.LookbackDays)
	bars, err := s.History.History(ctx, inst.ID, from, now)
	if err != nil {
		return Metrics{}, "history unavailable: " + err.Error()
	}
	if len(bars) < cfg.MinBars {
		return Metrics{}, fmt.Sprintf("only %d daily bars, %d needed", len(bars), cfg.MinBars)
	}
	m, err := Measure(inst, bars)
	if err != nil {
		return Metrics{}, err.Error()
	}
	m.DailyValueEUR = s.dailyValueEUR(ctx, inst, bars, now)
	return m, ""
}

func (s *Screener) dailyValueEUR(ctx context.Context, inst universe.Instrument, bars []data.Bar, now time.Time) float64 {
	tail := bars
	if len(tail) > liquidityLen {
		tail = tail[len(tail)-liquidityLen:]
	}
	var total float64
	for _, bar := range tail {
		total += bar.Close.InexactFloat64() * float64(bar.Volume)
	}
	value := total / float64(len(tail))
	switch {
	case inst.Currency == "" || inst.Currency == "EUR":
		return value
	case s.FX == nil:
		return 0
	}
	rate, err := s.FX.Rate(ctx, inst.Currency, now)
	if err != nil || rate.Equal(decimal.Zero) {
		return 0
	}
	return value * rate.InexactFloat64()
}

func (s *Screener) applyLimits(measured []Metrics, result *Result) []Metrics {
	cfg := s.Config.Screen
	kept := measured[:0]
	for _, m := range measured {
		switch {
		case cfg.MaxRiskClass > 0 && m.RiskClass > cfg.MaxRiskClass:
			result.Excluded = append(result.Excluded, Exclusion{m.Instrument.ID,
				fmt.Sprintf("risk class %d above the limit of %d", m.RiskClass, cfg.MaxRiskClass)})
		case cfg.MinDailyTradedValue > 0 && m.DailyValueEUR == 0:
			result.Excluded = append(result.Excluded, Exclusion{m.Instrument.ID, "traded value unknown"})
		case cfg.MinDailyTradedValue > 0 && m.DailyValueEUR < cfg.MinDailyTradedValue:
			result.Excluded = append(result.Excluded, Exclusion{m.Instrument.ID,
				fmt.Sprintf("traded value %.0f EUR a day below the minimum of %.0f", m.DailyValueEUR, cfg.MinDailyTradedValue)})
		default:
			kept = append(kept, m)
		}
	}
	return kept
}

// score sets Score to the mean percentile rank (0..1) of momentum and
// risk-adjusted return within the measured set.
func score(ms []Metrics) {
	if len(ms) == 0 {
		return
	}
	rank := func(value func(Metrics) float64) []float64 {
		order := make([]int, len(ms))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(a, b int) bool { return value(ms[order[a]]) < value(ms[order[b]]) })
		out := make([]float64, len(ms))
		for position, i := range order {
			if len(ms) > 1 {
				out[i] = float64(position) / float64(len(ms)-1)
			} else {
				out[i] = 1
			}
		}
		return out
	}
	momentum := rank(func(m Metrics) float64 { return m.MomentumPct })
	adjusted := rank(func(m Metrics) float64 { return m.RiskAdjusted })
	for i := range ms {
		ms[i].Score = (momentum[i] + adjusted[i]) / 2
	}
}

// diversify takes the best-scored instruments up to the configured maximum
// while respecting the per-country and per-sector caps.
func (s *Screener) diversify(ms []Metrics) []Metrics {
	sort.SliceStable(ms, func(i, j int) bool {
		if ms[i].Score != ms[j].Score {
			return ms[i].Score > ms[j].Score
		}
		return ms[i].Instrument.ID < ms[j].Instrument.ID
	})
	limit := s.Config.Agent.MaxCandidates
	if limit <= 0 || limit > len(ms) {
		limit = len(ms)
	}
	capFor := func(pct float64) int {
		if pct <= 0 {
			return limit
		}
		return max(1, int(math.Ceil(pct/100*float64(limit))))
	}
	countryCap := capFor(s.Config.Screen.MaxSharePerCountryPct)
	sectorCap := capFor(s.Config.Screen.MaxSharePerSectorPct)

	countries, sectors := map[string]int{}, map[string]int{}
	var picked []Metrics
	for _, m := range ms {
		if len(picked) == limit {
			break
		}
		country, sector := m.Instrument.Country, m.Instrument.Sector
		if country != "" && countries[country] >= countryCap {
			continue
		}
		if sector != "" && sectors[sector] >= sectorCap {
			continue
		}
		countries[country]++
		sectors[sector]++
		picked = append(picked, m)
	}
	return picked
}

// ErrNoInstruments is returned when there is nothing to screen.
var ErrNoInstruments = errors.New("screen: the universe is empty")
