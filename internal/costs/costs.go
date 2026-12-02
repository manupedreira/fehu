package costs

import (
	"fmt"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/config"
)

type Side string

const (
	Buy  Side = "BUY"
	Sell Side = "SELL"
)

type Calculator struct {
	cfg config.Config
}

func New(cfg config.Config) Calculator {
	return Calculator{cfg: cfg}
}

type TradeInput struct {
	Side           Side
	ISIN           string
	Quantity       int64
	Price          decimal.Decimal
	Currency       string
	FXRate         decimal.Decimal
	TradesInPeriod int
}

type TradeCosts struct {
	GrossEUR  decimal.Decimal
	FeeEUR    decimal.Decimal
	FXCostEUR decimal.Decimal
	CashEUR   decimal.Decimal
}

func (c Calculator) Trade(in TradeInput) (TradeCosts, error) {
	if in.Quantity <= 0 {
		return TradeCosts{}, fmt.Errorf("quantity must be positive")
	}
	fx, err := c.rate(in.Currency, in.FXRate)
	if err != nil {
		return TradeCosts{}, err
	}

	grossNative := in.Price.Mul(decimal.NewFromInt(in.Quantity))
	gross := grossNative.Mul(fx).Round(2)
	fee := c.brokerage(grossNative, in).Mul(fx).Round(2)

	fxCost := decimal.Zero
	if in.Currency != c.cfg.BaseCurrency {
		fxCost = gross.Mul(decimal.NewFromFloat(c.cfg.Costs.FXConversionRate)).Round(2)
	}

	cash := gross.Add(fee).Add(fxCost)
	if in.Side == Sell {
		cash = gross.Sub(fee).Sub(fxCost)
	}
	return TradeCosts{GrossEUR: gross, FeeEUR: fee, FXCostEUR: fxCost, CashEUR: cash}, nil
}

func (c Calculator) brokerage(amountNative decimal.Decimal, in TradeInput) decimal.Decimal {
	costs := c.cfg.Costs
	if in.Side == Buy && contains(costs.NoCommissionBuyISINs, in.ISIN) {
		return decimal.Zero
	}

	schedule := costs.Brokerage
	if costs.UseReducedBrokerage && costs.ReducedBrokerage != nil &&
		in.TradesInPeriod >= costs.ReducedBrokerageFromTrades {
		schedule = *costs.ReducedBrokerage
	}

	fee := decimal.NewFromFloat(schedule.Fixed).
		Add(amountNative.Mul(decimal.NewFromFloat(schedule.Rate)))
	limit := decimal.NewFromFloat(schedule.Cap)
	if amountNative.LessThan(decimal.NewFromFloat(costs.BrokerageCapBelowAmount)) && fee.GreaterThan(limit) {
		fee = limit
	}
	return fee
}

type DividendInput struct {
	Country       string
	Currency      string
	Quantity      int64
	GrossPerShare decimal.Decimal
	FXRate        decimal.Decimal
}

type DividendCosts struct {
	GrossNative              decimal.Decimal
	SourceWithholdingNative  decimal.Decimal
	SpanishWithholdingNative decimal.Decimal
	NetNative                decimal.Decimal
	FXCostEUR                decimal.Decimal
	NetEUR                   decimal.Decimal
}

func (c Calculator) Dividend(in DividendInput) (DividendCosts, error) {
	sourceRate, ok := c.cfg.Withholding.ByCountry[in.Country]
	if !ok {
		return DividendCosts{}, fmt.Errorf("no withholding rate configured for country %q", in.Country)
	}
	fx, err := c.rate(in.Currency, in.FXRate)
	if err != nil {
		return DividendCosts{}, err
	}

	gross := in.GrossPerShare.Mul(decimal.NewFromInt(in.Quantity)).Round(2)
	source := gross.Mul(decimal.NewFromFloat(sourceRate)).Round(2)
	spanish := decimal.Zero
	if in.Country != "ES" {
		spanish = gross.Mul(decimal.NewFromFloat(c.cfg.Withholding.SpanishRate)).Round(2)
	}
	net := gross.Sub(source).Sub(spanish)

	netEUR := net.Mul(fx).Round(2)
	fxCost := decimal.Zero
	if in.Currency != c.cfg.BaseCurrency {
		fxCost = netEUR.Mul(decimal.NewFromFloat(c.cfg.Costs.FXConversionRate)).Round(2)
	}

	return DividendCosts{
		GrossNative:              gross,
		SourceWithholdingNative:  source,
		SpanishWithholdingNative: spanish,
		NetNative:                net,
		FXCostEUR:                fxCost,
		NetEUR:                   netEUR.Sub(fxCost),
	}, nil
}

func (c Calculator) rate(currency string, fx decimal.Decimal) (decimal.Decimal, error) {
	if currency == c.cfg.BaseCurrency {
		return decimal.NewFromInt(1), nil
	}
	if !fx.IsPositive() {
		return decimal.Zero, fmt.Errorf("an FX rate is required for %s", currency)
	}
	return fx, nil
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
