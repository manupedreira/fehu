package costs

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/configtest"
)

func dec(t *testing.T, value string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(value)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func assertEqual(t *testing.T, name string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(dec(t, want)) {
		t.Errorf("%s = %s, want %s", name, got, want)
	}
}

func TestEURBuyFee(t *testing.T) {
	calc := New(configtest.Standard())
	got, err := calc.Trade(TradeInput{Side: Buy, Quantity: 10, Price: dec(t, "50"), Currency: "EUR"})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "gross", got.GrossEUR, "500")
	assertEqual(t, "fee", got.FeeEUR, "3.50")
	assertEqual(t, "fx cost", got.FXCostEUR, "0")
	assertEqual(t, "cash", got.CashEUR, "503.50")
}

func TestUSDBuyPaysFXConversion(t *testing.T) {
	calc := New(configtest.Standard())
	got, err := calc.Trade(TradeInput{
		Side: Buy, Quantity: 10, Price: dec(t, "100"), Currency: "USD", FXRate: dec(t, "0.9"),
	})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "gross", got.GrossEUR, "900")
	assertEqual(t, "fee", got.FeeEUR, "3.60")
	assertEqual(t, "fx cost", got.FXCostEUR, "4.50")
	assertEqual(t, "cash", got.CashEUR, "908.10")
}

func TestForeignTradeNeedsFXRate(t *testing.T) {
	calc := New(configtest.Standard())
	_, err := calc.Trade(TradeInput{Side: Buy, Quantity: 1, Price: dec(t, "10"), Currency: "USD"})
	if err == nil {
		t.Fatal("expected an error without an FX rate")
	}
}

func TestBrokerageIsCappedBelowThreshold(t *testing.T) {
	calc := New(configtest.Standard())
	got, err := calc.Trade(TradeInput{Side: Buy, Quantity: 200, Price: dec(t, "100"), Currency: "EUR"})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "fee", got.FeeEUR, "20")
}

func TestNoCommissionISINSkipsBuyFeeOnly(t *testing.T) {
	cfg := configtest.Standard()
	cfg.Costs.NoCommissionBuyISINs = []string{"IE00TEST0001"}
	calc := New(cfg)

	buy, _ := calc.Trade(TradeInput{Side: Buy, ISIN: "IE00TEST0001", Quantity: 10, Price: dec(t, "50"), Currency: "EUR"})
	sell, _ := calc.Trade(TradeInput{Side: Sell, ISIN: "IE00TEST0001", Quantity: 10, Price: dec(t, "50"), Currency: "EUR"})
	assertEqual(t, "buy fee", buy.FeeEUR, "0")
	assertEqual(t, "sell fee", sell.FeeEUR, "3.50")
}

func TestReducedTariffIsOffByDefault(t *testing.T) {
	cfg := configtest.Standard()
	input := TradeInput{Side: Buy, Quantity: 10, Price: dec(t, "50"), Currency: "EUR", TradesInPeriod: 20}

	base, _ := New(cfg).Trade(input)
	assertEqual(t, "base fee", base.FeeEUR, "3.50")

	cfg.Costs.UseReducedBrokerage = true
	reduced, _ := New(cfg).Trade(input)
	assertEqual(t, "reduced fee", reduced.FeeEUR, "1.75")
}

func TestUSDividendPaysBothWithholdings(t *testing.T) {
	calc := New(configtest.Standard())
	got, err := calc.Dividend(DividendInput{
		Country: "US", Currency: "USD", Quantity: 10, GrossPerShare: dec(t, "1"), FXRate: dec(t, "0.9"),
	})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "gross", got.GrossNative, "10")
	assertEqual(t, "source", got.SourceWithholdingNative, "1.50")
	assertEqual(t, "spanish", got.SpanishWithholdingNative, "1.90")
	assertEqual(t, "net native", got.NetNative, "6.60")
	assertEqual(t, "fx cost", got.FXCostEUR, "0.03")
	assertEqual(t, "net EUR", got.NetEUR, "5.91")
}

func TestSpanishDividendHasNoSecondWithholding(t *testing.T) {
	calc := New(configtest.Standard())
	got, err := calc.Dividend(DividendInput{Country: "ES", Currency: "EUR", Quantity: 100, GrossPerShare: dec(t, "0.5")})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "spanish", got.SpanishWithholdingNative, "0")
	assertEqual(t, "net EUR", got.NetEUR, "40.50")
}

func TestUnknownCountryIsRejected(t *testing.T) {
	calc := New(configtest.Standard())
	_, err := calc.Dividend(DividendInput{Country: "JP", Currency: "EUR", Quantity: 1, GrossPerShare: dec(t, "1")})
	if err == nil {
		t.Fatal("expected an error for a country without a configured rate")
	}
}
