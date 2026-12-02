package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/agent"
	"github.com/manupedreira/fehu/internal/configtest"
	"github.com/manupedreira/fehu/internal/data"
	"github.com/manupedreira/fehu/internal/journal"
	"github.com/manupedreira/fehu/internal/ledger"
	"github.com/manupedreira/fehu/internal/rules"
	"github.com/manupedreira/fehu/internal/screen"
	"github.com/manupedreira/fehu/internal/tools"
	"github.com/manupedreira/fehu/internal/universe"
)

var madrid, _ = time.LoadLocation("Europe/Madrid")
var now = time.Date(2027, 1, 12, 15, 0, 0, 0, madrid)

type market struct {
	data.MarketDataProvider
	prices map[string]string
	closes int
}

func (m market) Quote(_ context.Context, id string) (data.Quote, error) {
	p, ok := m.prices[id]
	if !ok {
		return data.Quote{}, data.ErrNotFound
	}
	price, _ := decimal.NewFromString(p)
	return data.Quote{InstrumentID: id, Price: price, At: now, Delay: 15 * time.Minute}, nil // currency left empty on purpose
}

func (m market) History(_ context.Context, id string, _, _ time.Time) ([]data.Bar, error) {
	bars := make([]data.Bar, m.closes)
	for i := range bars {
		price := 100 + float64(i)*0.1
		if i%2 == 1 {
			price *= 1.004
		}
		bars[i] = data.Bar{Date: now.AddDate(0, 0, i-m.closes), Close: decimal.NewFromFloat(price), Volume: 1000}
	}
	return bars, nil
}

func (m market) Dividends(context.Context, string, time.Time, time.Time) ([]data.Dividend, error) {
	return []data.Dividend{{ExDate: now.AddDate(0, -3, 0), PerShare: decimal.NewFromFloat(0.3), Currency: "EUR"}}, nil
}

func (m market) EarningsCalendar(context.Context, []string, time.Time, time.Time) ([]data.Earnings, error) {
	return nil, data.ErrUnsupported
}

type fx struct{}

func (fx) Rate(_ context.Context, currency string, _ time.Time) (decimal.Decimal, error) {
	if currency == "USD" {
		return decimal.NewFromFloat(0.5), nil
	}
	return decimal.Zero, data.ErrNotFound
}

type calendar struct{}

func (calendar) IsOpen(code string, _ time.Time) bool      { return code == "MC" }
func (calendar) NextOpen(_ string, at time.Time) time.Time { return at.Add(18 * time.Hour) }

func newDeps(t *testing.T) tools.Deps {
	t.Helper()
	cfg := configtest.Standard()
	state := ledger.NewState("manager")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(state.Apply(now.Add(-72*time.Hour), ledger.Deposit{AmountEUR: decimal.NewFromInt(10000)}))
	must(state.Apply(now.Add(-48*time.Hour), ledger.OrderCreated{OrderID: "o1", InstrumentID: "SAN.MC", Side: ledger.Buy, Quantity: 100, OrderType: "MARKET"}))
	must(state.Apply(now.Add(-48*time.Hour), ledger.OrderFilled{OrderID: "o1", InstrumentID: "SAN.MC", Currency: "EUR", Side: ledger.Buy, Quantity: 100,
		Price: decimal.NewFromInt(10), FXRate: decimal.NewFromInt(1), GrossEUR: decimal.NewFromInt(1000)}))

	instruments := map[string]universe.Instrument{
		"SAN.MC":  {ID: "SAN.MC", ISIN: "ISIN-SAN", Exchange: "MC", Currency: "EUR", Country: "ES", Sector: "Banks", Type: universe.Stock, RiskClass: 4},
		"IBE.MC":  {ID: "IBE.MC", ISIN: "ISIN-IBE", Exchange: "MC", Currency: "EUR", Country: "ES", Sector: "Utilities", Type: universe.Stock, RiskClass: 3},
		"AAPL.US": {ID: "AAPL.US", ISIN: "ISIN-AAPL", Exchange: "US", Currency: "USD", Country: "US", Sector: "Technology", Type: universe.Stock, RiskClass: 4},
	}
	j, err := journal.Open(context.Background(), filepath.Join(t.TempDir(), "j.db"))
	must(err)
	t.Cleanup(func() { j.Close() })

	return tools.Deps{
		Config: cfg, Market: market{prices: map[string]string{"SAN.MC": "12", "IBE.MC": "10", "AAPL.US": "200"}, closes: 300},
		FX: fx{}, Calendar: calendar{}, Journal: j,
		State: func() *ledger.State { return state },
		Instrument: func(_ context.Context, id string) (universe.Instrument, error) {
			if in, ok := instruments[id]; ok {
				return in, nil
			}
			return universe.Instrument{}, data.ErrNotFound
		},
		Candidates: func() []screen.Metrics {
			return []screen.Metrics{{Instrument: instruments["IBE.MC"], RiskClass: 3, Score: 0.9}}
		},
		Engine:                     rules.New(cfg),
		Filter:                     configtest.StandardFilter(),
		BenchmarkCountryWeightsPct: map[string]float64{"US": 5, "ES": 1},
		Location:                   madrid, ReviewKind: rules.Scheduled,
		ScheduledTradesToday: func() int { return 0 },
		Now:                  func() time.Time { return now },
	}
}

func call(t *testing.T, set map[string]agent.Tool, name, args string) map[string]any {
	t.Helper()
	tool, ok := set[name]
	if !ok {
		t.Fatalf("no tool %s", name)
	}
	value, err := tool.Handler(context.Background(), json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	raw, _ := json.Marshal(value)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s returned %s", name, raw)
	}
	return out
}

func TestEveryToolHasAValidSchema(t *testing.T) {
	set := tools.Build(newDeps(t))
	if len(set) != 10 {
		t.Errorf("%d tools", len(set))
	}
	for name, tool := range set {
		var schema map[string]any
		if tool.Description == "" || json.Unmarshal(tool.InputSchema, &schema) != nil || schema["type"] != "object" {
			t.Errorf("%s has no description or a bad schema", name)
		}
	}
}

func TestPortfolio(t *testing.T) {
	out := call(t, tools.Build(newDeps(t)), "get_portfolio", `{}`)
	if out["cashEUR"].(float64) != 9000 || out["totalEUR"].(float64) != 10200 {
		t.Errorf("totals: %v", out)
	}
	positions := out["positions"].([]any)
	first := positions[0].(map[string]any)
	if len(positions) != 1 || first["priceEUR"].(float64) != 12 || first["gainEUR"].(float64) != 200 || first["riskClass"].(float64) != 4 {
		t.Errorf("position: %v", first)
	}
	if out["averageRiskClass"].(float64) != 4 || out["countryWeightsPct"].(map[string]any)["ES"].(float64) != 11.76 {
		t.Errorf("concentration: %v", out)
	}
	quota := out["quota"].(map[string]any)
	if quota["remainingToday"].(float64) != 5 || quota["scheduledRemaining"].(float64) != 3 {
		t.Errorf("quota: %v", quota)
	}
}

func TestQuoteUsesTheInstrumentCurrencyWhenTheProviderOmitsIt(t *testing.T) {
	out := call(t, tools.Build(newDeps(t)), "get_quote", `{"instrumentId":"AAPL.US"}`)
	if out["currency"] != "USD" || out["priceEUR"].(float64) != 100 || out["delayMinutes"].(float64) != 15 {
		t.Errorf("quote: %v", out)
	}
	set := tools.Build(newDeps(t))
	if _, err := set["get_quote"].Handler(context.Background(), json.RawMessage(`{"instrumentId":"NOPE.MC"}`)); err == nil {
		t.Error("unknown instrument should fail")
	}
	if _, err := set["get_quote"].Handler(context.Background(), json.RawMessage(`{"instrumentId":`)); err == nil {
		t.Error("bad arguments should fail")
	}
}

func TestCheckOrdersAppliesTheRules(t *testing.T) {
	out := call(t, tools.Build(newDeps(t)), "check_orders", `{"orders":[
		{"instrumentId":"IBE.MC","side":"BUY","quantity":10},
		{"instrumentId":"IBE.MC","side":"BUY","quantity":5000},
		{"instrumentId":"SAN.MC","side":"SELL","quantity":999},
		{"instrumentId":"NOPE.MC","side":"BUY","quantity":1}]}`)
	results := out["results"].([]any)
	if len(results) != 4 {
		t.Fatalf("results: %v", results)
	}
	accepted := func(i int) bool { return results[i].(map[string]any)["accepted"].(bool) }
	if !accepted(0) || accepted(1) || accepted(2) || accepted(3) {
		t.Errorf("decisions: %v", results)
	}
	if results[1].(map[string]any)["violations"] == nil {
		t.Error("violations should be listed")
	}
	if results[3].(map[string]any)["note"] == nil {
		t.Error("an unknown instrument should explain itself")
	}
}

func TestHistoryAndCandidates(t *testing.T) {
	set := tools.Build(newDeps(t))
	out := call(t, set, "get_history", `{"instrumentId":"SAN.MC","days":30}`)
	if len(out["closes"].([]any)) != 30 || out["metrics"] == nil {
		t.Errorf("history: %v", out)
	}
	cands := call(t, set, "get_candidates", `{}`)["candidates"].([]any)
	if len(cands) != 1 || cands[0].(map[string]any)["instrumentId"] != "IBE.MC" {
		t.Errorf("candidates: %v", cands)
	}
}

func TestAgendaNewsFXAndMarketStatus(t *testing.T) {
	set := tools.Build(newDeps(t))
	agenda := call(t, set, "get_agenda", `{"instrumentIds":["SAN.MC"]}`)
	if agenda["dividendsLast12Months"] == nil || agenda["upcomingEarnings"] == "" {
		t.Errorf("agenda: %v", agenda)
	}
	if s, _ := agenda["upcomingEarnings"].(string); s == "" {
		t.Errorf("earnings should explain they are unavailable: %v", agenda["upcomingEarnings"])
	}
	if news := call(t, set, "get_news", `{}`); news["available"] != false {
		t.Errorf("news: %v", news)
	}
	if rate := call(t, set, "get_fx", `{"currency":"USD"}`); rate["eurPerUnit"].(float64) != 0.5 {
		t.Errorf("fx: %v", rate)
	}
	if _, err := set["get_fx"].Handler(context.Background(), json.RawMessage(`{"currency":"XXX"}`)); !errors.Is(err, data.ErrNotFound) {
		t.Errorf("unknown currency: %v", err)
	}
	status := call(t, set, "get_market_status", `{"exchanges":["MC","US"]}`)
	if status["MC"].(map[string]any)["open"] != true || status["US"].(map[string]any)["open"] != false {
		t.Errorf("status: %v", status)
	}
}

func TestJournalTool(t *testing.T) {
	deps := newDeps(t)
	result := agent.Result{Response: agent.Response{CashDecision: agent.CashDecision{Action: "HOLD_CASH", Rationale: "waiting"}, MarketView: "calm"}}
	if err := deps.Journal.RecordReview(context.Background(), now, journal.ReviewRecord{ID: "r1", Kind: "SCHEDULED", Outcome: "COMPLETED"}, &result); err != nil {
		t.Fatal(err)
	}
	out := call(t, tools.Build(deps), "get_journal", `{}`)
	if len(out["recentReviews"].([]any)) != 1 {
		t.Errorf("journal: %v", out)
	}
}
