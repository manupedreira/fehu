package rules

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/configtest"
	"github.com/manupedreira/fehu/internal/ledger"
	"github.com/manupedreira/fehu/internal/universe"
)

var madrid = mustLocation("Europe/Madrid")

func mustLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

func dec(t *testing.T, value string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(value)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

var now = time.Date(2027, 1, 12, 15, 0, 0, 0, madrid)

type fixture struct {
	t           *testing.T
	state       *ledger.State
	instruments map[string]universe.Instrument
	quotes      map[string]Quote
	orders      int
}

func newFixture(t *testing.T, cash string) *fixture {
	t.Helper()
	f := &fixture{
		t:           t,
		state:       ledger.NewState("manager"),
		instruments: map[string]universe.Instrument{},
		quotes:      map[string]Quote{},
	}
	if err := f.state.Apply(now.Add(-48*time.Hour), ledger.Deposit{AmountEUR: dec(t, cash)}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) instrument(id, sector, country string, riskClass int, price string) {
	f.instruments[id] = universe.Instrument{
		ID: id, ISIN: "ISIN-" + id, Exchange: "MC", Currency: "EUR", Country: country,
		Sector: sector, Type: universe.Stock, RiskClass: riskClass,
	}
	f.quotes[id] = Quote{Price: dec(f.t, price), FXRate: decimal.NewFromInt(1)}
}

func (f *fixture) hold(id string, quantity int64, at time.Time) {
	f.t.Helper()
	f.orders++
	orderID := id + "-" + at.Format(time.RFC3339Nano) + string(rune('a'+f.orders))
	price := f.quotes[id].Price
	if err := f.state.Apply(at, ledger.OrderCreated{
		OrderID: orderID, InstrumentID: id, Side: ledger.Buy, Quantity: quantity, OrderType: "MARKET",
	}); err != nil {
		f.t.Fatal(err)
	}
	if err := f.state.Apply(at, ledger.OrderFilled{
		OrderID: orderID, InstrumentID: id, Currency: "EUR", Side: ledger.Buy, Quantity: quantity,
		Price: price, FXRate: decimal.NewFromInt(1), GrossEUR: price.Mul(decimal.NewFromInt(quantity)),
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) input(kind ReviewKind) Input {
	return Input{
		State: f.state, Instruments: f.instruments, Quotes: f.quotes,
		Filter: configtest.StandardFilter(), BenchmarkCountryWeightsPct: map[string]float64{"US": 5, "ES": 1},
		Now: now, Location: madrid, ReviewKind: kind,
	}
}

func buy(id string, quantity int64) Order {
	return Order{InstrumentID: id, Side: ledger.Buy, Quantity: quantity}
}

func sell(id string, quantity int64) Order {
	return Order{InstrumentID: id, Side: ledger.Sell, Quantity: quantity}
}

func has(decision Decision, code string) bool {
	for _, v := range decision.Violations {
		if v.Code == code {
			return true
		}
	}
	return false
}

func assertRejected(t *testing.T, decision Decision, code string) {
	t.Helper()
	if !has(decision, code) {
		t.Fatalf("expected violation %s, got %+v", code, decision.Violations)
	}
}

func evaluate(f *fixture, kind ReviewKind, orders ...Order) []Decision {
	return New(configtest.Standard()).Evaluate(f.input(kind), orders)
}

func TestModestPurchaseIsAccepted(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("A", "Banks", "ES", 4, "10")

	got := evaluate(f, Scheduled, buy("A", 10))
	if !got[0].Accepted() {
		t.Fatalf("unexpected violations: %+v", got[0].Violations)
	}
}

func TestUnknownInstrumentIsRejected(t *testing.T) {
	f := newFixture(t, "10000")
	assertRejected(t, evaluate(f, Scheduled, buy("NOPE", 1))[0], CodeUnknownInstrument)
}

func TestInstrumentOutsideTheUniverseIsRejected(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("A", "Banks", "CH", 4, "10")
	inst := f.instruments["A"]
	inst.Exchange = "SW"
	f.instruments["A"] = inst

	assertRejected(t, evaluate(f, Scheduled, buy("A", 10))[0], CodeUniverse)
}

func TestMissingRiskClassIsRejected(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("A", "Banks", "ES", 0, "10")
	assertRejected(t, evaluate(f, Scheduled, buy("A", 10))[0], CodeUnknownRiskClass)
}

func TestPurchaseBeyondCashIsRejected(t *testing.T) {
	f := newFixture(t, "100")
	f.instrument("A", "Banks", "ES", 4, "10")
	assertRejected(t, evaluate(f, Scheduled, buy("A", 10))[0], CodeInsufficientCash)
}

func TestSellingMoreThanHeldIsRejected(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("A", "Banks", "ES", 4, "10")
	f.hold("A", 5, now.Add(-24*time.Hour))
	assertRejected(t, evaluate(f, Scheduled, sell("A", 6))[0], CodeInsufficientShare)
}

func TestSellingIgnoresConcentrationAndUniverse(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("A", "Banks", "ES", 4, "10")
	f.hold("A", 90, now.Add(-24*time.Hour))
	inst := f.instruments["A"]
	inst.Exchange = "SW"
	f.instruments["A"] = inst

	if got := evaluate(f, Scheduled, sell("A", 90)); !got[0].Accepted() {
		t.Fatalf("selling should always be possible: %+v", got[0].Violations)
	}
}

func TestPositionLimit(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("A", "Banks", "ES", 4, "10")
	assertRejected(t, evaluate(f, Scheduled, buy("A", 150))[0], CodePositionLimit)
}

func TestHighRiskPositionLimit(t *testing.T) {
	f := newFixture(t, "10000")
	for _, id := range []string{"S1", "S2", "S3", "S4", "S5"} {
		f.instrument(id, "Sector-"+id, "ES", 2, "10")
		f.hold(id, 90, now.Add(-24*time.Hour))
	}
	f.quotes["CRYPTO"] = Quote{Price: dec(t, "10"), FXRate: decimal.NewFromInt(1)}
	f.instruments["CRYPTO"] = universe.Instrument{
		ID: "CRYPTO", ISIN: "ISIN-CRYPTO", Exchange: "XETRA", Currency: "EUR",
		Type: universe.ETN, RiskClass: 6,
	}

	assertRejected(t, evaluate(f, Scheduled, buy("CRYPTO", 70))[0], CodeHighRiskLimit)
	if got := evaluate(f, Scheduled, buy("CRYPTO", 40)); !got[0].Accepted() {
		t.Fatalf("4%% in a class 6 instrument beside safe positions should pass: %+v", got[0].Violations)
	}
}

func TestSectorLimit(t *testing.T) {
	f := newFixture(t, "10000")
	for _, id := range []string{"B1", "B2", "B3", "B4"} {
		f.instrument(id, "Banks", "ES", 3, "10")
	}
	f.hold("B1", 90, now.Add(-24*time.Hour))
	f.hold("B2", 90, now.Add(-24*time.Hour))
	f.hold("B3", 90, now.Add(-24*time.Hour))

	assertRejected(t, evaluate(f, Scheduled, buy("B4", 90))[0], CodeSectorLimit)
}

func TestCountryLimitUsesBenchmarkWeightPlusPoints(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("U1", "Tech", "US", 3, "10")
	f.instrument("U2", "Health", "US", 3, "10")
	f.instrument("U3", "Energy", "US", 3, "10")
	f.hold("U1", 90, now.Add(-24*time.Hour))
	f.hold("U2", 90, now.Add(-24*time.Hour))

	assertRejected(t, evaluate(f, Scheduled, buy("U3", 90))[0], CodeCountryLimit)
}

func TestPortfolioRiskCannotExceedTheLimit(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("RISKY", "Tech", "US", 5, "10")
	assertRejected(t, evaluate(f, Scheduled, buy("RISKY", 50))[0], CodePortfolioRisk)

	f.instrument("SAFE", "Utilities", "ES", 2, "10")
	f.hold("SAFE", 90, now.Add(-24*time.Hour))
	if got := evaluate(f, Scheduled, buy("RISKY", 50)); !got[0].Accepted() {
		t.Fatalf("a small risky position beside a safe one should pass: %+v", got[0].Violations)
	}
}

func TestDailyQuotaCountsExecutedAndPendingOrders(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("A", "Banks", "ES", 4, "10")
	for i := 0; i < 3; i++ {
		f.hold("A", 1, now.Add(-time.Duration(3-i)*time.Hour))
	}
	for i := 0; i < 2; i++ {
		id := "pending-" + string(rune('a'+i))
		if err := f.state.Apply(now, ledger.OrderCreated{
			OrderID: id, InstrumentID: "A", Side: ledger.Buy, Quantity: 1, OrderType: "MARKET",
		}); err != nil {
			t.Fatal(err)
		}
	}

	assertRejected(t, evaluate(f, Extraordinary, buy("A", 1))[0], CodeQuotaDaily)
}

func TestScheduledReviewsLeaveTheReserveToExtraordinaryOnes(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("A", "Banks", "ES", 4, "10")

	scheduled := f.input(Scheduled)
	scheduled.ScheduledTradesToday = 3
	got := New(configtest.Standard()).Evaluate(scheduled, []Order{buy("A", 1)})
	assertRejected(t, got[0], CodeQuotaScheduled)

	extraordinary := f.input(Extraordinary)
	extraordinary.ScheduledTradesToday = 3
	got = New(configtest.Standard()).Evaluate(extraordinary, []Order{buy("A", 1)})
	if !got[0].Accepted() {
		t.Fatalf("an extraordinary review may use the reserve: %+v", got[0].Violations)
	}
}

func TestOrdersInTheSameBatchShareTheSameLimits(t *testing.T) {
	f := newFixture(t, "10000")
	f.instrument("A", "Banks", "ES", 4, "10")

	got := evaluate(f, Scheduled, buy("A", 70), buy("A", 70))
	if !got[0].Accepted() {
		t.Fatalf("first purchase should pass: %+v", got[0].Violations)
	}
	assertRejected(t, got[1], CodePositionLimit)
}

func TestScheduledQuotaIsConsumedWithinTheBatch(t *testing.T) {
	f := newFixture(t, "10000")
	for _, id := range []string{"A", "B", "C", "D"} {
		f.instrument(id, "Sector-"+id, "ES", 3, "10")
	}

	got := evaluate(f, Scheduled, buy("A", 10), buy("B", 10), buy("C", 10), buy("D", 10))
	for i := 0; i < 3; i++ {
		if !got[i].Accepted() {
			t.Fatalf("order %d should pass: %+v", i, got[i].Violations)
		}
	}
	assertRejected(t, got[3], CodeQuotaScheduled)
}
