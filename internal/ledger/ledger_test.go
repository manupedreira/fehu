package ledger

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/configtest"
	"github.com/manupedreira/fehu/internal/costs"
)

const portfolio = "manager"

type harness struct {
	t      *testing.T
	path   string
	ledger *Ledger
	calc   costs.Calculator
	orders int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return &harness{t: t, path: path, ledger: l, calc: costs.New(configtest.Standard())}
}

func dec(t *testing.T, value string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(value)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func at(day int, hour int) time.Time {
	return time.Date(2027, time.January, day, hour, 0, 0, 0, time.UTC)
}

func (h *harness) append(when time.Time, payload Payload) error {
	_, err := h.ledger.Append(context.Background(), when, portfolio, payload)
	return err
}

func (h *harness) mustAppend(when time.Time, payload Payload) {
	h.t.Helper()
	if err := h.append(when, payload); err != nil {
		h.t.Fatalf("%s: %v", payload.EventType(), err)
	}
}

func (h *harness) deposit(when time.Time, amount string) {
	h.t.Helper()
	h.mustAppend(when, Deposit{AmountEUR: dec(h.t, amount)})
}

func (h *harness) trade(when time.Time, side Side, instrument, currency string, qty int64, price, fx string) error {
	h.t.Helper()
	h.orders++
	id := fmt.Sprintf("order-%d", h.orders)
	h.mustAppend(when, OrderCreated{OrderID: id, InstrumentID: instrument, Side: side, Quantity: qty, OrderType: "MARKET"})

	rate := decimal.Zero
	if fx != "" {
		rate = dec(h.t, fx)
	}
	priced, err := h.calc.Trade(costs.TradeInput{
		Side: costs.Side(side), Quantity: qty, Price: dec(h.t, price), Currency: currency, FXRate: rate,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if rate.IsZero() {
		rate = decimal.NewFromInt(1)
	}
	return h.append(when, OrderFilled{
		OrderID: id, InstrumentID: instrument, Currency: currency, Side: side, Quantity: qty,
		Price: dec(h.t, price), FXRate: rate, GrossEUR: priced.GrossEUR, FeeEUR: priced.FeeEUR,
		FXCostEUR: priced.FXCostEUR, QuoteRef: "test-quote",
	})
}

func (h *harness) mustTrade(when time.Time, side Side, instrument, currency string, qty int64, price, fx string) {
	h.t.Helper()
	if err := h.trade(when, side, instrument, currency, qty, price, fx); err != nil {
		h.t.Fatal(err)
	}
}

func assertDecimal(t *testing.T, name string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(dec(t, want)) {
		t.Errorf("%s = %s, want %s", name, got, want)
	}
}

func TestBuyAndSellInEUR(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustTrade(at(4, 9), Buy, "SAN.MC", "EUR", 10, "50", "")

	state := h.ledger.State(portfolio)
	assertDecimal(t, "cash after buy", state.Cash, "9496.50")

	h.mustTrade(at(5, 9), Sell, "SAN.MC", "EUR", 4, "60", "")

	state = h.ledger.State(portfolio)
	assertDecimal(t, "cash after sell", state.Cash, "9733.26")
	if got := state.Positions["SAN.MC"].Quantity(); got != 6 {
		t.Fatalf("remaining quantity = %d, want 6", got)
	}
	sale := state.Realisations[0]
	assertDecimal(t, "gain", sale.GainEUR, "35.36")
	assertDecimal(t, "price effect", sale.PriceEffectEUR, "40")
	assertDecimal(t, "fx effect", sale.FXEffectEUR, "0")
	assertDecimal(t, "costs", sale.CostsEUR, "4.64")
}

func TestBuyAndSellInUSDWithFXAndFees(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustTrade(at(4, 15), Buy, "AAPL.US", "USD", 10, "100", "0.9")

	assertDecimal(t, "cash after buy", h.ledger.State(portfolio).Cash, "9091.90")

	h.mustTrade(at(11, 15), Sell, "AAPL.US", "USD", 10, "110", "0.95")

	state := h.ledger.State(portfolio)
	assertDecimal(t, "cash after sell", state.Cash, "10127.77")
	sale := state.Realisations[0]
	assertDecimal(t, "gain", sale.GainEUR, "127.77")
	assertDecimal(t, "price effect", sale.PriceEffectEUR, "90")
	assertDecimal(t, "fx effect", sale.FXEffectEUR, "55")
	assertDecimal(t, "costs", sale.CostsEUR, "17.23")
	assertDecimal(t, "fx costs paid", state.FXCostsPaidEUR, "9.73")
}

func TestSaleConsumesLotsInFIFOOrder(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustTrade(at(4, 9), Buy, "SAN.MC", "EUR", 10, "10", "")
	h.mustTrade(at(5, 9), Buy, "SAN.MC", "EUR", 10, "20", "")
	h.mustTrade(at(6, 9), Buy, "SAN.MC", "EUR", 10, "30", "")
	h.mustTrade(at(7, 9), Sell, "SAN.MC", "EUR", 15, "40", "")

	state := h.ledger.State(portfolio)
	lots := state.Positions["SAN.MC"].Lots
	if len(lots) != 2 || lots[0].Quantity != 5 || lots[1].Quantity != 10 {
		t.Fatalf("remaining lots = %+v, want quantities [5 10]", lots)
	}
	assertDecimal(t, "partial lot cost", lots[0].CostEUR, "101.60")
	assertDecimal(t, "untouched lot cost", lots[1].CostEUR, "303.30")

	if len(state.Realisations) != 2 {
		t.Fatalf("got %d realisations, want 2", len(state.Realisations))
	}
	assertDecimal(t, "gain on first lot", state.Realisations[0].GainEUR, "294.50")
	assertDecimal(t, "gain on second lot", state.Realisations[1].GainEUR, "97.20")
	assertDecimal(t, "total proceeds", state.Realisations[0].ProceedsEUR.Add(state.Realisations[1].ProceedsEUR), "596.40")
}

func TestUSDividendRecordsBothWithholdings(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustTrade(at(4, 15), Buy, "AAPL.US", "USD", 10, "100", "0.9")

	paid, err := h.calc.Dividend(costs.DividendInput{
		Country: "US", Currency: "USD", Quantity: 10, GrossPerShare: dec(t, "1"), FXRate: dec(t, "0.9"),
	})
	if err != nil {
		t.Fatal(err)
	}
	cashBefore := h.ledger.State(portfolio).Cash

	h.mustAppend(at(20, 8), Dividend{
		InstrumentID: "AAPL.US", Country: "US", Currency: "USD",
		ExDate: at(15, 0), PayDate: at(20, 0), Quantity: 10,
		GrossNative: paid.GrossNative, SourceWithholdingNative: paid.SourceWithholdingNative,
		SpanishWithholdingNative: paid.SpanishWithholdingNative, NetNative: paid.NetNative,
		FXRate: dec(t, "0.9"), FXCostEUR: paid.FXCostEUR, NetEUR: paid.NetEUR,
	})

	state := h.ledger.State(portfolio)
	assertDecimal(t, "cash received", state.Cash.Sub(cashBefore), "5.91")
	assertDecimal(t, "dividends on position", state.Positions["AAPL.US"].DividendsNetEUR, "5.91")
}

func TestDividendRequiresSharesHeldOnExDate(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustTrade(at(18, 9), Buy, "AAPL.US", "USD", 10, "100", "0.9")

	err := h.append(at(20, 8), Dividend{
		InstrumentID: "AAPL.US", Country: "US", Currency: "USD",
		ExDate: at(15, 0), PayDate: at(20, 0), Quantity: 10,
		NetEUR: dec(t, "5.91"),
	})
	if !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("got %v, want ErrInvalidEvent for a purchase after the ex-date", err)
	}
}

func TestSplitAdjustsLotsWithoutChangingCost(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustTrade(at(4, 9), Buy, "SAN.MC", "EUR", 10, "100", "")
	before := h.ledger.State(portfolio).Positions["SAN.MC"].Lots[0].CostEUR

	h.mustAppend(at(10, 8), CorporateAction{InstrumentID: "SAN.MC", Kind: SplitKind, Numerator: 2, Denominator: 1})

	lot := h.ledger.State(portfolio).Positions["SAN.MC"].Lots[0]
	if lot.Quantity != 20 {
		t.Fatalf("quantity = %d, want 20", lot.Quantity)
	}
	assertDecimal(t, "price", lot.PriceNative, "50")
	assertDecimal(t, "cost basis", lot.CostEUR, before.String())
}

func TestSplitLeavingFractionsIsRejected(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustTrade(at(4, 9), Buy, "SAN.MC", "EUR", 5, "100", "")

	err := h.append(at(10, 8), CorporateAction{InstrumentID: "SAN.MC", Kind: SplitKind, Numerator: 3, Denominator: 2})
	if !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("got %v, want ErrInvalidEvent", err)
	}
}

func TestStateRebuiltFromEventsMatchesStoredState(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustTrade(at(4, 9), Buy, "SAN.MC", "EUR", 10, "10", "")
	h.mustTrade(at(4, 15), Buy, "AAPL.US", "USD", 10, "100", "0.9")
	h.mustTrade(at(5, 9), Sell, "SAN.MC", "EUR", 4, "12", "")
	h.mustAppend(at(6, 8), Fee{AmountEUR: dec(t, "1.20"), Reason: "custody"})
	h.mustAppend(at(7, 8), CorporateAction{InstrumentID: "AAPL.US", Kind: SplitKind, Numerator: 2, Denominator: 1})
	h.mustAppend(at(8, 8), OrderRejected{OrderID: "never-created", Reasons: []string{"sector limit"}})

	want := h.ledger.State(portfolio).Snapshot()

	events, err := h.ledger.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	if got := replayed[portfolio].Snapshot(); string(got) != string(want) {
		t.Errorf("replayed state differs from the stored state\n got: %s\nwant: %s", got, want)
	}

	if err := h.ledger.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(context.Background(), h.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.State(portfolio).Snapshot(); string(got) != string(want) {
		t.Errorf("reopened state differs from the stored state\n got: %s\nwant: %s", got, want)
	}
}

func TestOrderPlacedAt2230CountsForTheNextDay(t *testing.T) {
	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	h.deposit(time.Date(2027, 1, 5, 8, 0, 0, 0, madrid), "10000")

	placed := time.Date(2027, 1, 5, 22, 30, 0, 0, madrid)
	filled := time.Date(2027, 1, 6, 9, 0, 0, 0, madrid)
	h.mustAppend(placed, OrderCreated{OrderID: "late", InstrumentID: "SAN.MC", Side: Buy, Quantity: 10, OrderType: "MARKET"})

	state := h.ledger.State(portfolio)
	if state.PendingCount() != 1 || state.FillsOn(placed, madrid) != 0 {
		t.Fatalf("pending = %d, fills on order day = %d; want 1 and 0", state.PendingCount(), state.FillsOn(placed, madrid))
	}

	priced, _ := h.calc.Trade(costs.TradeInput{Side: costs.Buy, Quantity: 10, Price: dec(t, "5"), Currency: "EUR"})
	h.mustAppend(filled, OrderFilled{
		OrderID: "late", InstrumentID: "SAN.MC", Currency: "EUR", Side: Buy, Quantity: 10,
		Price: dec(t, "5"), FXRate: decimal.NewFromInt(1), GrossEUR: priced.GrossEUR, FeeEUR: priced.FeeEUR,
	})

	state = h.ledger.State(portfolio)
	if got := state.FillsOn(placed, madrid); got != 0 {
		t.Errorf("fills on the day the order was placed = %d, want 0", got)
	}
	if got := state.FillsOn(filled, madrid); got != 1 {
		t.Errorf("fills on the day it executed = %d, want 1", got)
	}
	if state.PendingCount() != 0 {
		t.Errorf("pending = %d, want 0", state.PendingCount())
	}
}

func TestInsufficientCashRejectsTheFillAndStoresNothing(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "100")

	err := h.trade(at(4, 9), Buy, "SAN.MC", "EUR", 10, "50", "")
	if !errors.Is(err, ErrInsufficientCash) {
		t.Fatalf("got %v, want ErrInsufficientCash", err)
	}
	assertDecimal(t, "cash", h.ledger.State(portfolio).Cash, "100")
	events, _ := h.ledger.Events(context.Background())
	if len(events) != 2 {
		t.Errorf("stored %d events, want 2 (deposit and order only)", len(events))
	}
}

func TestSellingMoreThanHeldIsRejected(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustTrade(at(4, 9), Buy, "SAN.MC", "EUR", 5, "10", "")

	if err := h.trade(at(5, 9), Sell, "SAN.MC", "EUR", 6, "10", ""); !errors.Is(err, ErrInsufficientShares) {
		t.Fatalf("got %v, want ErrInsufficientShares", err)
	}
}

func TestFillMustMatchItsOrder(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "10000")
	h.mustAppend(at(4, 9), OrderCreated{OrderID: "o1", InstrumentID: "SAN.MC", Side: Buy, Quantity: 10, OrderType: "MARKET"})

	err := h.append(at(4, 10), OrderFilled{
		OrderID: "o1", InstrumentID: "SAN.MC", Currency: "EUR", Side: Buy, Quantity: 11,
		Price: dec(t, "10"), FXRate: decimal.NewFromInt(1), GrossEUR: dec(t, "110"),
	})
	if !errors.Is(err, ErrOrderMismatch) {
		t.Fatalf("got %v, want ErrOrderMismatch", err)
	}
}

func TestEventsCannotBeModifiedOrDeleted(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "100")

	if _, err := h.ledger.db.Exec(`UPDATE events SET payload = '{}'`); err == nil {
		t.Error("UPDATE on events should be rejected")
	}
	if _, err := h.ledger.db.Exec(`DELETE FROM events`); err == nil {
		t.Error("DELETE on events should be rejected")
	}
}

func TestEventsMustNotGoBackInTime(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(5, 8), "100")
	if err := h.append(at(4, 8), Deposit{AmountEUR: dec(t, "100")}); !errors.Is(err, ErrOutOfOrder) {
		t.Fatalf("got %v, want ErrOutOfOrder", err)
	}
}

func TestPortfoliosAreIndependent(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "1000")
	if _, err := h.ledger.Append(context.Background(), at(4, 8), "benchmark", Deposit{AmountEUR: dec(t, "500")}); err != nil {
		t.Fatal(err)
	}
	assertDecimal(t, "manager cash", h.ledger.State("manager").Cash, "1000")
	assertDecimal(t, "benchmark cash", h.ledger.State("benchmark").Cash, "500")
}

func TestPortfolioResetClearsTheState(t *testing.T) {
	h := newHarness(t)
	h.deposit(at(4, 8), "1000")
	h.mustTrade(at(4, 9), Buy, "SAN.MC", "EUR", 5, "10", "")
	h.mustAppend(at(5, 8), PortfolioReset{Reason: "end of dry run"})

	state := h.ledger.State(portfolio)
	if !state.Cash.IsZero() || len(state.Positions) != 0 {
		t.Fatalf("state after reset: cash %s, positions %d", state.Cash, len(state.Positions))
	}
}
