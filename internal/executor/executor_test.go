package executor_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/agent"
	"github.com/manupedreira/fehu/internal/configtest"
	"github.com/manupedreira/fehu/internal/data"
	"github.com/manupedreira/fehu/internal/executor"
	"github.com/manupedreira/fehu/internal/ledger"
	"github.com/manupedreira/fehu/internal/rules"
	"github.com/manupedreira/fehu/internal/universe"
)

var t0 = time.Date(2027, 1, 12, 9, 0, 0, 0, time.UTC) // a Tuesday

type market struct {
	data.MarketDataProvider
	price map[string]string
}

func (m *market) Quote(_ context.Context, id string) (data.Quote, error) {
	p, _ := decimal.NewFromString(m.price[id])
	return data.Quote{InstrumentID: id, Price: p, At: time.Now(), Delay: 15 * time.Minute}, nil
}

type fx struct{}

func (fx) Rate(context.Context, string, time.Time) (decimal.Decimal, error) {
	return decimal.NewFromFloat(0.5), nil
}

type cal struct{ open bool }

func (c *cal) IsOpen(string, time.Time) bool { return c.open }
func (c *cal) NextOpen(_ string, at time.Time) time.Time {
	return at.Add(15 * time.Hour) // pretend tomorrow's open
}

type rig struct {
	ex     *executor.Executor
	ledger *ledger.Ledger
	market *market
	cal    *cal
	now    time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	l, err := ledger.Open(context.Background(), filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	r := &rig{ledger: l, market: &market{price: map[string]string{"SAN.MC": "10", "AAPL.US": "100"}}, cal: &cal{open: true}, now: t0}
	if _, err := l.Append(context.Background(), t0.Add(-time.Hour), "manager", ledger.Deposit{AmountEUR: decimal.NewFromInt(10000)}); err != nil {
		t.Fatal(err)
	}
	instruments := map[string]universe.Instrument{
		"SAN.MC":  {ID: "SAN.MC", ISIN: "I1", Exchange: "MC", Currency: "EUR"},
		"AAPL.US": {ID: "AAPL.US", ISIN: "I2", Exchange: "US", Currency: "USD"},
	}
	r.ex = &executor.Executor{
		Ledger: l, Portfolio: "manager", Market: r.market, FX: fx{}, Calendar: r.cal,
		Instrument: func(_ context.Context, id string) (universe.Instrument, error) { return instruments[id], nil },
		Config:     configtest.Standard(), Now: func() time.Time { return r.now },
	}
	return r
}

func order(id string, side ledger.Side, qty int64, kind string, limit string) agent.ProposedOrder {
	o := agent.ProposedOrder{Order: rules.Order{InstrumentID: id, Side: side, Quantity: qty}, OrderType: kind, Source: "newOrders[0]"}
	if limit != "" {
		l, _ := decimal.NewFromString(limit)
		o.LimitPrice = &l
	}
	return o
}

func accept(n int) []rules.Decision { return make([]rules.Decision, n) }

func (r *rig) state() *ledger.State { return r.ledger.State("manager") }

func TestMarketOrderFillsWithSlippageAndCosts(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	out, err := r.ex.Submit(ctx, "S-1", []agent.ProposedOrder{order("SAN.MC", ledger.Buy, 100, "MARKET", "")}, accept(1))
	if err != nil || out[0].Status != "PENDING" || r.state().PendingCount() != 1 {
		t.Fatalf("submit: %+v %v", out, err)
	}
	filled, err := r.ex.Process(ctx)
	if err != nil || len(filled) != 1 || filled[0].Status != "FILLED" {
		t.Fatalf("process: %+v %v", filled, err)
	}
	// 10 plus 0.05% slippage.
	if !filled[0].Price.Equal(decimal.NewFromFloat(10.005)) {
		t.Errorf("price %s", filled[0].Price)
	}
	state := r.state()
	if state.PendingCount() != 0 || state.Positions["SAN.MC"].Quantity() != 100 || !state.Cash.LessThan(decimal.NewFromInt(9000)) {
		t.Errorf("state: cash=%s pending=%d", state.Cash, state.PendingCount())
	}
}

func TestOrderPlacedWhileClosedWaitsForTheOpen(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.cal.open = false
	r.ex.Submit(ctx, "S-1", []agent.ProposedOrder{order("SAN.MC", ledger.Buy, 10, "MARKET", "")}, accept(1))
	if out, _ := r.ex.Process(ctx); len(out) != 0 || r.state().PendingCount() != 1 {
		t.Fatal("must stay pending while closed")
	}
	r.cal.open = true
	r.now = r.now.Add(15 * time.Hour)
	if out, _ := r.ex.Process(ctx); len(out) != 1 || out[0].Status != "FILLED" {
		t.Fatalf("should fill at the open: %+v", out)
	}
}

func TestForeignCurrencyUsesTheRate(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.ex.Submit(ctx, "S-1", []agent.ProposedOrder{order("AAPL.US", ledger.Buy, 10, "MARKET", "")}, accept(1))
	r.ex.Process(ctx)
	position := r.state().Positions["AAPL.US"]
	if position == nil || position.Currency != "USD" || !position.Lots[0].FXRate.Equal(decimal.NewFromFloat(0.5)) {
		t.Fatalf("position: %+v", position)
	}
	if r.state().FXCostsPaidEUR.IsZero() {
		t.Error("an FX cost should be charged")
	}
}

func TestLimitOrders(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.ex.Submit(ctx, "S-1", []agent.ProposedOrder{order("SAN.MC", ledger.Buy, 10, "LIMIT", "9.50")}, accept(1))
	if out, _ := r.ex.Process(ctx); len(out) != 0 {
		t.Fatal("price 10 is above the limit of 9.50")
	}
	r.market.price["SAN.MC"] = "9.40"
	out, _ := r.ex.Process(ctx)
	if len(out) != 1 || out[0].Status != "FILLED" || out[0].Price.GreaterThan(decimal.NewFromFloat(9.5)) {
		t.Fatalf("should fill at or below the limit: %+v", out)
	}

	// A limit that is never touched expires after its session.
	r.market.price["SAN.MC"] = "10"
	r.ex.Submit(ctx, "S-2", []agent.ProposedOrder{order("SAN.MC", ledger.Buy, 10, "LIMIT", "5")}, accept(1))
	r.now = r.now.Add(10 * time.Hour)
	out, _ = r.ex.Process(ctx)
	if len(out) != 1 || out[0].Status != "EXPIRED" || r.state().PendingCount() != 0 {
		t.Fatalf("should expire: %+v", out)
	}
}

func TestRefusedOrdersAreRecordedWithReasons(t *testing.T) {
	r := newRig(t)
	decisions := []rules.Decision{{Violations: []rules.Violation{{Code: rules.CodePositionLimit, Message: "too big"}}}}
	out, err := r.ex.Submit(context.Background(), "S-1", []agent.ProposedOrder{order("SAN.MC", ledger.Buy, 1, "MARKET", "")}, decisions)
	if err != nil || out[0].Status != "REJECTED" || len(out[0].Reasons) != 1 || r.state().PendingCount() != 0 {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	events, _ := r.ledger.Events(context.Background())
	if events[len(events)-1].Type != ledger.TypeOrderRejected {
		t.Errorf("last event %s", events[len(events)-1].Type)
	}
}

func TestOrderThatNoLongerFitsIsRejectedAtFill(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.ex.Submit(ctx, "S-1", []agent.ProposedOrder{order("SAN.MC", ledger.Buy, 900, "MARKET", "")}, accept(1)) // ~9,000
	r.market.price["SAN.MC"] = "12"                                                                           // now ~10,800 > cash
	out, err := r.ex.Process(ctx)
	if err != nil || len(out) != 1 || out[0].Status != "REJECTED" || r.state().PendingCount() != 0 {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

func TestSellFillsAndReducesThePosition(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.ex.Submit(ctx, "S-1", []agent.ProposedOrder{order("SAN.MC", ledger.Buy, 100, "MARKET", "")}, accept(1))
	r.ex.Process(ctx)
	r.now = r.now.Add(time.Hour)
	r.ex.Submit(ctx, "S-2", []agent.ProposedOrder{order("SAN.MC", ledger.Sell, 40, "MARKET", "")}, accept(1))
	out, _ := r.ex.Process(ctx)
	if len(out) != 1 || out[0].Status != "FILLED" || r.state().Positions["SAN.MC"].Quantity() != 60 {
		t.Fatalf("out=%+v", out)
	}
}
