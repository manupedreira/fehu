// Package tools builds the read-only tools the manager agent may call. Every
// number the agent sees comes from here, computed by the service. None of the
// tools changes anything: the agent's only action is to propose orders.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/agent"
	"github.com/manupedreira/fehu/internal/config"
	"github.com/manupedreira/fehu/internal/data"
	"github.com/manupedreira/fehu/internal/journal"
	"github.com/manupedreira/fehu/internal/ledger"
	"github.com/manupedreira/fehu/internal/rules"
	"github.com/manupedreira/fehu/internal/screen"
	"github.com/manupedreira/fehu/internal/universe"
)

// Deps is everything the tools read from. It is built once per review.
type Deps struct {
	Config   config.Config
	Market   data.MarketDataProvider
	FX       data.FXProvider
	News     data.NewsProvider // optional
	Calendar data.MarketCalendar
	Journal  *journal.Journal

	// State returns the manager's portfolio as the ledger sees it now.
	State func() *ledger.State
	// Instrument returns an instrument with its risk class filled in.
	Instrument func(ctx context.Context, id string) (universe.Instrument, error)
	// Candidates returns the latest result of the weekly screen.
	Candidates func() []screen.Metrics

	Engine                     rules.Engine
	Filter                     universe.Filter
	BenchmarkCountryWeightsPct map[string]float64
	Location                   *time.Location
	ReviewKind                 rules.ReviewKind
	ScheduledTradesToday       func() int
	Now                        func() time.Time
}

type toolFunc func(ctx context.Context, args json.RawMessage) (any, error)

func decode(args json.RawMessage, into any) error {
	if len(args) == 0 || string(args) == "null" {
		args = []byte("{}")
	}
	if err := json.Unmarshal(args, into); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// round4 keeps tool output readable. It is for display only; the ledger and
// the rules engine keep full decimal precision.
func round4(d decimal.Decimal) float64 { return d.Round(4).InexactFloat64() }

func roundf(value float64, places int) float64 {
	scale := math.Pow(10, float64(places))
	return math.Round(value*scale) / scale
}

// Build returns the tools keyed by name.
func Build(d Deps) map[string]agent.Tool {
	t := &toolbox{d}
	define := func(description, schema string, handler toolFunc) agent.Tool {
		return agent.Tool{Description: description, InputSchema: json.RawMessage(schema), Handler: handler}
	}
	ids := `{"type":"object","required":["instrumentIds"],"properties":{"instrumentIds":{"type":"array","items":{"type":"string"},"maxItems":10}}}`
	return map[string]agent.Tool{
		"get_portfolio": define("Current cash, open positions with cost, price, weight and risk class, concentration by country and sector, average risk class and the remaining trade quota.",
			`{"type":"object","properties":{}}`, t.portfolio),
		"get_quote": define("Latest price of one instrument, in its currency and in EUR, with the data delay.",
			`{"type":"object","required":["instrumentId"],"properties":{"instrumentId":{"type":"string"}}}`, t.quote),
		"get_history": define("Daily closes and computed metrics (volatility, risk class, returns, drawdown) of one instrument.",
			`{"type":"object","required":["instrumentId"],"properties":{"instrumentId":{"type":"string"},"days":{"type":"integer","minimum":10,"maximum":400}}}`, t.history),
		"get_agenda": define("Dividends of the last 12 months and upcoming earnings dates for up to 10 instruments. Earnings may be unavailable.",
			ids, t.agenda),
		"get_news": define("Recent news about instruments, or general market news when no instrument is given. May be unavailable.",
			`{"type":"object","properties":{"instrumentIds":{"type":"array","items":{"type":"string"},"maxItems":10},"sinceHours":{"type":"integer","minimum":1,"maximum":168}}}`, t.news),
		"get_candidates": define("The weekly screen's ranked candidates with their metrics.",
			`{"type":"object","properties":{}}`, t.candidates),
		"check_orders": define("Dry run: runs draft orders together through the rules engine and reports each one's violations. Nothing is placed.",
			`{"type":"object","required":["orders"],"properties":{"orders":{"type":"array","maxItems":10,"items":{"type":"object","required":["instrumentId","side","quantity"],"properties":{"instrumentId":{"type":"string"},"side":{"enum":["BUY","SELL"]},"quantity":{"type":"integer","minimum":1}}}}}}`, t.checkOrders),
		"get_journal": define("Open investment theses with their invalidation conditions, and the latest reviews with their decisions.",
			`{"type":"object","properties":{"limit":{"type":"integer","minimum":1,"maximum":30}}}`, t.journal),
		"get_market_status": define("Whether each exchange is open now and when it next opens.",
			`{"type":"object","properties":{"exchanges":{"type":"array","items":{"type":"string"}}}}`, t.marketStatus),
		"get_fx": define("EUR value of one unit of a currency, using the latest ECB reference rate.",
			`{"type":"object","required":["currency"],"properties":{"currency":{"type":"string"}}}`, t.fx),
	}
}

type toolbox struct{ d Deps }

func (t *toolbox) eurRate(ctx context.Context, currency string) (decimal.Decimal, error) {
	if currency == "" || currency == "EUR" {
		return decimal.NewFromInt(1), nil
	}
	if t.d.FX == nil {
		return decimal.Zero, errors.New("no FX provider configured")
	}
	return t.d.FX.Rate(ctx, currency, t.d.Now())
}

// priced is a quote ready for the rules engine and for display.
type priced struct {
	instrument universe.Instrument
	quote      data.Quote
	fx         decimal.Decimal
}

func (p priced) priceEUR() decimal.Decimal { return p.quote.Price.Mul(p.fx) }

func (t *toolbox) price(ctx context.Context, id string) (priced, error) {
	instrument, err := t.d.Instrument(ctx, id)
	if err != nil {
		return priced{}, fmt.Errorf("%s: %w", id, err)
	}
	quote, err := t.d.Market.Quote(ctx, id)
	if err != nil {
		return priced{}, fmt.Errorf("%s: no price available: %w", id, err)
	}
	if quote.Currency == "" {
		quote.Currency = instrument.Currency
	}
	fx, err := t.eurRate(ctx, quote.Currency)
	if err != nil {
		return priced{}, fmt.Errorf("%s: no FX rate for %s: %w", id, quote.Currency, err)
	}
	return priced{instrument, quote, fx}, nil
}

func (t *toolbox) quote(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct{ InstrumentID string }
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	p, err := t.price(ctx, in.InstrumentID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"instrumentId": in.InstrumentID, "price": round4(p.quote.Price), "currency": p.quote.Currency,
		"fxToEUR": p.fx.Round(6).InexactFloat64(), "priceEUR": round4(p.priceEUR()),
		"asOf": p.quote.At, "delayMinutes": int(p.quote.Delay.Minutes()),
	}, nil
}

func (t *toolbox) history(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		InstrumentID string
		Days         int
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if in.Days <= 0 {
		in.Days = 120
	}
	in.Days = min(in.Days, 400)
	instrument, err := t.d.Instrument(ctx, in.InstrumentID)
	if err != nil {
		return nil, err
	}
	now := t.d.Now()
	bars, err := t.d.Market.History(ctx, in.InstrumentID, now.AddDate(0, 0, -t.d.Config.Screen.LookbackDays), now)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"instrumentId": in.InstrumentID, "bars": len(bars)}
	if metrics, err := screen.Measure(instrument, bars); err == nil {
		out["metrics"] = metricsView(metrics)
	} else {
		out["metricsNote"] = err.Error()
	}
	if len(bars) > in.Days {
		bars = bars[len(bars)-in.Days:]
	}
	closes := make([][2]any, 0, len(bars))
	for _, bar := range bars {
		closes = append(closes, [2]any{bar.Date.Format("2006-01-02"), round4(bar.Close)})
	}
	out["closes"] = closes
	return out, nil
}

func metricsView(m screen.Metrics) map[string]any {
	return map[string]any{
		"instrumentId": m.Instrument.ID, "name": m.Instrument.Name, "country": m.Instrument.Country,
		"sector": m.Instrument.Sector, "type": m.Instrument.Type, "currency": m.Instrument.Currency,
		"riskClass": m.RiskClass, "volatilityPct": roundf(m.VolatilityPct, 1),
		"return1MPct": roundf(m.Return1MPct, 1), "return3MPct": roundf(m.Return3MPct, 1),
		"return6MPct": roundf(m.Return6MPct, 1), "return12MPct": roundf(m.Return12MPct, 1),
		"momentumPct": roundf(m.MomentumPct, 1), "maxDrawdownPct": roundf(m.MaxDrawdownPct, 1),
		"dailyTradedValueEUR": roundf(m.DailyValueEUR, 0), "score": roundf(m.Score, 2), "lastClose": roundf(m.LastClose, 4),
	}
}

func (t *toolbox) candidates(context.Context, json.RawMessage) (any, error) {
	list := t.d.Candidates()
	out := make([]map[string]any, 0, len(list))
	for _, m := range list {
		out = append(out, metricsView(m))
	}
	return map[string]any{"candidates": out}, nil
}

func (t *toolbox) agenda(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct{ InstrumentIDs []string }
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	now := t.d.Now()
	dividends := map[string]any{}
	for _, id := range in.InstrumentIDs {
		list, err := t.d.Market.Dividends(ctx, id, now.AddDate(-1, 0, 0), now)
		if err != nil {
			dividends[id] = map[string]string{"error": err.Error()}
			continue
		}
		rows := make([]map[string]any, 0, len(list))
		for _, dv := range list {
			row := map[string]any{"exDate": dv.ExDate.Format("2006-01-02"), "perShare": round4(dv.PerShare), "currency": dv.Currency}
			if !dv.PayDate.IsZero() {
				row["payDate"] = dv.PayDate.Format("2006-01-02")
			}
			rows = append(rows, row)
		}
		dividends[id] = rows
	}
	out := map[string]any{"dividendsLast12Months": dividends}
	earnings, err := t.d.Market.EarningsCalendar(ctx, in.InstrumentIDs, now, now.AddDate(0, 2, 0))
	switch {
	case err == nil:
		rows := make([]map[string]string, 0, len(earnings))
		for _, e := range earnings {
			rows = append(rows, map[string]string{"instrumentId": e.InstrumentID, "date": e.Date.Format("2006-01-02")})
		}
		out["upcomingEarnings"] = rows
	default:
		out["upcomingEarnings"] = "unavailable: " + err.Error()
	}
	return out, nil
}

func (t *toolbox) news(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		InstrumentIDs []string
		SinceHours    int
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if t.d.News == nil {
		return map[string]any{"available": false, "note": "no news source is configured; decide without news and say so"}, nil
	}
	if in.SinceHours <= 0 {
		in.SinceHours = 24
	}
	since := t.d.Now().Add(-time.Duration(min(in.SinceHours, 168)) * time.Hour)
	var items []data.NewsItem
	var err error
	if len(in.InstrumentIDs) > 0 {
		items, err = t.d.News.NewsFor(ctx, in.InstrumentIDs, since)
	} else {
		items, err = t.d.News.MarketNews(ctx, since)
	}
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		rows = append(rows, map[string]any{"instrumentId": item.InstrumentID, "headline": item.Headline,
			"summary": item.Summary, "publishedAt": item.PublishedAt, "url": item.URL})
	}
	return map[string]any{"available": true, "items": rows}, nil
}

func (t *toolbox) journal(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct{ Limit int }
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = t.d.Config.Agent.RecentJournalEntries
	}
	theses, err := t.d.Journal.OpenTheses(ctx)
	if err != nil {
		return nil, err
	}
	recent, err := t.d.Journal.Recent(ctx, min(in.Limit, 30))
	if err != nil {
		return nil, err
	}
	return map[string]any{"openTheses": theses, "recentReviews": recent}, nil
}

func (t *toolbox) marketStatus(_ context.Context, args json.RawMessage) (any, error) {
	var in struct{ Exchanges []string }
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if t.d.Calendar == nil {
		return nil, errors.New("no market calendar configured")
	}
	if len(in.Exchanges) == 0 {
		in.Exchanges = []string{"MC", "XETRA", "PA", "AS", "LS", "MI", "LSE", "US"}
	}
	now := t.d.Now()
	out := map[string]any{}
	for _, code := range in.Exchanges {
		row := map[string]any{"open": t.d.Calendar.IsOpen(code, now)}
		if next := t.d.Calendar.NextOpen(code, now); !next.IsZero() {
			row["nextOpen"] = next.In(t.d.Location).Format(time.RFC3339)
		}
		out[code] = row
	}
	return out, nil
}

func (t *toolbox) fx(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct{ Currency string }
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	rate, err := t.eurRate(ctx, in.Currency)
	if err != nil {
		return nil, err
	}
	return map[string]any{"currency": in.Currency, "eurPerUnit": rate.Round(6).InexactFloat64()}, nil
}

func (t *toolbox) portfolio(ctx context.Context, _ json.RawMessage) (any, error) {
	state := t.d.State()
	type row struct {
		p        priced
		quantity int64
		value    decimal.Decimal
		cost     decimal.Decimal
	}
	var rows []row
	invested := decimal.Zero
	var unpriced []string
	for _, position := range state.OpenPositions() {
		p, err := t.price(ctx, position.InstrumentID)
		if err != nil {
			unpriced = append(unpriced, position.InstrumentID)
			continue
		}
		r := row{p: p, quantity: position.Quantity()}
		for _, lot := range position.Lots {
			r.cost = r.cost.Add(lot.CostEUR)
		}
		r.value = decimal.NewFromInt(r.quantity).Mul(p.priceEUR())
		invested = invested.Add(r.value)
		rows = append(rows, r)
	}
	total := state.Cash.Add(invested)
	weight := func(v decimal.Decimal) float64 {
		if total.IsZero() {
			return 0
		}
		return roundf(v.Div(total).InexactFloat64()*100, 2)
	}

	sort.Slice(rows, func(i, j int) bool { return rows[i].p.instrument.ID < rows[j].p.instrument.ID })
	positions := make([]map[string]any, 0, len(rows))
	byCountry, bySector := map[string]decimal.Decimal{}, map[string]decimal.Decimal{}
	riskWeight := decimal.Zero
	for _, r := range rows {
		in := r.p.instrument
		gain := r.value.Sub(r.cost)
		positions = append(positions, map[string]any{
			"instrumentId": in.ID, "name": in.Name, "country": in.Country, "sector": in.Sector, "type": in.Type,
			"quantity": r.quantity, "priceEUR": round4(r.p.priceEUR()), "valueEUR": round4(r.value),
			"costEUR": round4(r.cost), "gainEUR": round4(gain), "weightPct": weight(r.value), "riskClass": in.RiskClass,
		})
		byCountry[in.Country] = byCountry[in.Country].Add(r.value)
		bySector[in.Sector] = bySector[in.Sector].Add(r.value)
		riskWeight = riskWeight.Add(r.value.Mul(decimal.NewFromInt(int64(in.RiskClass))))
	}
	share := func(m map[string]decimal.Decimal) map[string]float64 {
		out := map[string]float64{}
		for k, v := range m {
			out[k] = weight(v)
		}
		return out
	}
	avgRisk := 0.0
	if invested.IsPositive() {
		avgRisk = roundf(riskWeight.Div(invested).InexactFloat64(), 2)
	}

	usedToday := state.FillsOn(t.d.Now(), t.d.Location) + state.PendingCount()
	quota := map[string]any{"maxPerDay": t.d.Config.TradeQuota.MaxPerDay, "usedToday": usedToday,
		"remainingToday": max(t.d.Config.TradeQuota.MaxPerDay-usedToday, 0), "reviewKind": t.d.ReviewKind}
	if t.d.ReviewKind == rules.Scheduled {
		scheduled := t.d.ScheduledTradesToday()
		quota["scheduledRemaining"] = max(t.d.Config.TradeQuota.MaxScheduled-scheduled, 0)
	}
	return map[string]any{
		"cashEUR": round4(state.Cash), "investedEUR": round4(invested), "totalEUR": round4(total),
		"cashPct": weight(state.Cash), "positions": positions, "countryWeightsPct": share(byCountry),
		"sectorWeightsPct": share(bySector), "averageRiskClass": avgRisk, "pendingOrders": state.PendingCount(),
		"quota": quota, "unpricedPositions": unpriced,
	}, nil
}

func (t *toolbox) checkOrders(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		Orders []struct {
			InstrumentID string
			Side         ledger.Side
			Quantity     int64
		}
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	orders := make([]rules.Order, 0, len(in.Orders))
	for _, o := range in.Orders {
		orders = append(orders, rules.Order{InstrumentID: o.InstrumentID, Side: o.Side, Quantity: o.Quantity})
	}
	decisions, unknown := Evaluate(ctx, t.d, orders)

	rows := make([]map[string]any, 0, len(decisions))
	for _, d := range decisions {
		row := map[string]any{"instrumentId": d.Order.InstrumentID, "side": d.Order.Side, "quantity": d.Order.Quantity, "accepted": d.Accepted()}
		var violations []map[string]string
		for _, v := range d.Violations {
			violations = append(violations, map[string]string{"code": v.Code, "message": v.Message})
		}
		if len(violations) > 0 {
			row["violations"] = violations
		}
		if why, ok := unknown[d.Order.InstrumentID]; ok {
			row["note"] = why
		}
		rows = append(rows, row)
	}
	return map[string]any{"results": rows}, nil
}

// Evaluate runs orders together through the rules engine against the current
// portfolio and live quotes. The second result explains instruments that could
// not be priced; the engine rejects their orders.
func Evaluate(ctx context.Context, d Deps, orders []rules.Order) ([]rules.Decision, map[string]string) {
	t := &toolbox{d}
	state := d.State()
	instruments := map[string]universe.Instrument{}
	quotes := map[string]rules.Quote{}
	need := map[string]bool{}
	for _, position := range state.OpenPositions() {
		need[position.InstrumentID] = true
	}
	for _, o := range orders {
		need[o.InstrumentID] = true
	}
	unknown := map[string]string{}
	for id := range need {
		p, err := t.price(ctx, id)
		if err != nil {
			unknown[id] = err.Error()
			continue
		}
		instruments[id] = p.instrument
		quotes[id] = rules.Quote{Price: p.quote.Price, FXRate: p.fx}
	}
	scheduled := 0
	if d.ScheduledTradesToday != nil {
		scheduled = d.ScheduledTradesToday()
	}
	return d.Engine.Evaluate(rules.Input{
		State: state, Instruments: instruments, Quotes: quotes, Filter: d.Filter,
		BenchmarkCountryWeightsPct: d.BenchmarkCountryWeightsPct, Now: d.Now(), Location: d.Location,
		ReviewKind: d.ReviewKind, ScheduledTradesToday: scheduled,
	}, orders), unknown
}
