package rules

import (
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/config"
	"github.com/manupedreira/fehu/internal/costs"
	"github.com/manupedreira/fehu/internal/ledger"
	"github.com/manupedreira/fehu/internal/universe"
)

type ReviewKind string

const (
	Scheduled     ReviewKind = "SCHEDULED"
	Extraordinary ReviewKind = "EXTRAORDINARY"
)

const (
	CodeUnknownInstrument = "UNKNOWN_INSTRUMENT"
	CodeMissingQuote      = "MISSING_QUOTE"
	CodeInvalidQuantity   = "INVALID_QUANTITY"
	CodeUniverse          = "UNIVERSE"
	CodeUnknownRiskClass  = "UNKNOWN_RISK_CLASS"
	CodeInsufficientCash  = "INSUFFICIENT_CASH"
	CodeInsufficientShare = "INSUFFICIENT_SHARES"
	CodeQuotaDaily        = "QUOTA_DAILY"
	CodeQuotaScheduled    = "QUOTA_SCHEDULED"
	CodePositionLimit     = "POSITION_LIMIT"
	CodeHighRiskLimit     = "HIGH_RISK_LIMIT"
	CodeSectorLimit       = "SECTOR_LIMIT"
	CodeCountryLimit      = "COUNTRY_LIMIT"
	CodePortfolioRisk     = "PORTFOLIO_RISK"
)

type Order struct {
	InstrumentID string
	Side         ledger.Side
	Quantity     int64
}

type Quote struct {
	Price  decimal.Decimal
	FXRate decimal.Decimal
}

func (q Quote) PriceEUR() decimal.Decimal {
	return q.Price.Mul(q.FXRate)
}

type Input struct {
	State                      *ledger.State
	Instruments                map[string]universe.Instrument
	Quotes                     map[string]Quote
	Filter                     universe.Filter
	BenchmarkCountryWeightsPct map[string]float64
	Now                        time.Time
	Location                   *time.Location
	ReviewKind                 ReviewKind
	ScheduledTradesToday       int
}

type Violation struct {
	Code    string
	Message string
}

type Decision struct {
	Order      Order
	Violations []Violation
}

func (d Decision) Accepted() bool {
	return len(d.Violations) == 0
}

type Engine struct {
	cfg  config.Config
	calc costs.Calculator
}

func New(cfg config.Config) Engine {
	return Engine{cfg: cfg, calc: costs.New(cfg)}
}

type book struct {
	cash     decimal.Decimal
	holdings map[string]int64
}

func (e Engine) Evaluate(in Input, orders []Order) []Decision {
	b := book{cash: in.State.Cash, holdings: map[string]int64{}}
	for id, position := range in.State.Positions {
		if quantity := position.Quantity(); quantity > 0 {
			b.holdings[id] = quantity
		}
	}

	executedToday := in.State.FillsOn(in.Now, in.Location) + in.State.PendingCount()
	accepted := 0
	decisions := make([]Decision, 0, len(orders))

	for _, order := range orders {
		decision := Decision{Order: order}
		decision.Violations = e.checkQuota(in, executedToday+accepted, accepted)
		if decision.Accepted() {
			decision.Violations = e.checkOrder(in, &b, order)
		}
		if decision.Accepted() {
			accepted++
		}
		decisions = append(decisions, decision)
	}
	return decisions
}

func (e Engine) checkQuota(in Input, usedToday, acceptedInThisBatch int) []Violation {
	var violations []Violation
	if usedToday >= e.cfg.TradeQuota.MaxPerDay {
		violations = append(violations, Violation{CodeQuotaDaily,
			fmt.Sprintf("the daily quota of %d trades is used up", e.cfg.TradeQuota.MaxPerDay)})
	}
	if in.ReviewKind == Scheduled &&
		in.ScheduledTradesToday+acceptedInThisBatch >= e.cfg.TradeQuota.MaxScheduled {
		violations = append(violations, Violation{CodeQuotaScheduled,
			fmt.Sprintf("scheduled reviews may use at most %d trades a day; the rest is reserved for extraordinary reviews",
				e.cfg.TradeQuota.MaxScheduled)})
	}
	return violations
}

func (e Engine) checkOrder(in Input, b *book, order Order) []Violation {
	if order.Quantity <= 0 {
		return []Violation{{CodeInvalidQuantity, "the quantity must be positive"}}
	}
	instrument, ok := in.Instruments[order.InstrumentID]
	if !ok {
		return []Violation{{CodeUnknownInstrument, fmt.Sprintf("%s is not a known instrument", order.InstrumentID)}}
	}
	quote, ok := in.Quotes[order.InstrumentID]
	if !ok {
		return []Violation{{CodeMissingQuote, fmt.Sprintf("there is no quote for %s", order.InstrumentID)}}
	}

	if order.Side == ledger.Sell {
		return e.checkSell(b, order, instrument, quote)
	}
	return e.checkBuy(in, b, order, instrument, quote)
}

func (e Engine) checkSell(b *book, order Order, instrument universe.Instrument, quote Quote) []Violation {
	if b.holdings[order.InstrumentID] < order.Quantity {
		return []Violation{{CodeInsufficientShare,
			fmt.Sprintf("cannot sell %d of %s: only %d held", order.Quantity, order.InstrumentID, b.holdings[order.InstrumentID])}}
	}
	priced, err := e.calc.Trade(costs.TradeInput{
		Side: costs.Sell, ISIN: instrument.ISIN, Quantity: order.Quantity,
		Price: quote.Price, Currency: instrument.Currency, FXRate: quote.FXRate,
	})
	if err != nil {
		return []Violation{{CodeMissingQuote, err.Error()}}
	}
	b.cash = b.cash.Add(priced.CashEUR)
	b.holdings[order.InstrumentID] -= order.Quantity
	return nil
}

func (e Engine) checkBuy(in Input, b *book, order Order, instrument universe.Instrument, quote Quote) []Violation {
	var violations []Violation

	if err := in.Filter.Check(instrument); err != nil {
		violations = append(violations, Violation{CodeUniverse, err.Error()})
	}
	if instrument.RiskClass < 1 || instrument.RiskClass > 7 {
		violations = append(violations, Violation{CodeUnknownRiskClass,
			fmt.Sprintf("%s has no risk class", order.InstrumentID)})
	}

	slippage := decimal.NewFromFloat(e.cfg.Costs.SimulatedSlippageRate)
	priced, err := e.calc.Trade(costs.TradeInput{
		Side: costs.Buy, ISIN: instrument.ISIN, Quantity: order.Quantity,
		Price:    quote.Price.Mul(decimal.NewFromInt(1).Add(slippage)),
		Currency: instrument.Currency, FXRate: quote.FXRate,
	})
	if err != nil {
		return append(violations, Violation{CodeMissingQuote, err.Error()})
	}

	if b.cash.LessThan(priced.CashEUR) {
		violations = append(violations, Violation{CodeInsufficientCash,
			fmt.Sprintf("the purchase costs %s EUR with fees and only %s EUR is available", priced.CashEUR, b.cash)})
		return violations
	}

	after := book{cash: b.cash.Sub(priced.CashEUR), holdings: copyHoldings(b.holdings)}
	after.holdings[order.InstrumentID] += order.Quantity

	exposure, missing := e.exposure(in, after)
	if missing != "" {
		return append(violations, Violation{CodeMissingQuote, fmt.Sprintf("there is no quote for held instrument %s", missing)})
	}
	violations = append(violations, e.concentration(in, instrument, order.InstrumentID, exposure)...)

	if len(violations) == 0 {
		*b = after
	}
	return violations
}

type exposures struct {
	total      decimal.Decimal
	invested   decimal.Decimal
	byID       map[string]decimal.Decimal
	riskWeight decimal.Decimal
}

func (e Engine) exposure(in Input, b book) (exposures, string) {
	result := exposures{byID: map[string]decimal.Decimal{}}
	for id, quantity := range b.holdings {
		if quantity <= 0 {
			continue
		}
		quote, ok := in.Quotes[id]
		if !ok {
			return exposures{}, id
		}
		value := quote.PriceEUR().Mul(decimal.NewFromInt(quantity))
		result.byID[id] = value
		result.invested = result.invested.Add(value)
		result.riskWeight = result.riskWeight.Add(value.Mul(decimal.NewFromInt(int64(in.Instruments[id].RiskClass))))
	}
	result.total = b.cash.Add(result.invested)
	return result, ""
}

func (e Engine) concentration(in Input, bought universe.Instrument, id string, x exposures) []Violation {
	if !x.total.IsPositive() {
		return nil
	}
	var violations []Violation
	pct := func(value decimal.Decimal) decimal.Decimal {
		return value.Div(x.total).Mul(decimal.NewFromInt(100))
	}
	over := func(value decimal.Decimal, limit float64) bool {
		return pct(value).GreaterThan(decimal.NewFromFloat(limit))
	}

	risk := e.cfg.Risk
	if over(x.byID[id], risk.MaxPositionPct) {
		violations = append(violations, Violation{CodePositionLimit,
			fmt.Sprintf("%s would weigh %s%% of the portfolio; the limit is %v%%", id, pct(x.byID[id]).Round(1), risk.MaxPositionPct)})
	}
	if bought.RiskClass >= risk.HighRiskFromClass && over(x.byID[id], risk.MaxHighRiskPositionPct) {
		violations = append(violations, Violation{CodeHighRiskLimit,
			fmt.Sprintf("%s is risk class %d and would weigh %s%%; the limit for class %d and above is %v%%",
				id, bought.RiskClass, pct(x.byID[id]).Round(1), risk.HighRiskFromClass, risk.MaxHighRiskPositionPct)})
	}

	if bought.Sector != "" {
		sector := e.sumWhere(in, x, func(i universe.Instrument) bool { return i.Sector == bought.Sector })
		if over(sector, risk.MaxSectorPct) {
			violations = append(violations, Violation{CodeSectorLimit,
				fmt.Sprintf("sector %q would weigh %s%%; the limit is %v%%", bought.Sector, pct(sector).Round(1), risk.MaxSectorPct)})
		}
	}
	if bought.Country != "" && bought.Type == universe.Stock {
		country := e.sumWhere(in, x, func(i universe.Instrument) bool {
			return i.Country == bought.Country && i.Type == universe.Stock
		})
		limit := in.BenchmarkCountryWeightsPct[bought.Country] + risk.CountryPointsOverBenchmark
		if over(country, limit) {
			violations = append(violations, Violation{CodeCountryLimit,
				fmt.Sprintf("country %s would weigh %s%%; the limit is %v%% (benchmark weight plus %v points)",
					bought.Country, pct(country).Round(1), limit, risk.CountryPointsOverBenchmark)})
		}
	}

	if x.invested.IsPositive() {
		average := x.riskWeight.Div(x.invested)
		if average.GreaterThan(decimal.NewFromFloat(risk.MaxPortfolioRiskClass)) {
			violations = append(violations, Violation{CodePortfolioRisk,
				fmt.Sprintf("the average risk class would be %s; the limit is %v", average.Round(2), risk.MaxPortfolioRiskClass)})
		}
	}
	return violations
}

func (e Engine) sumWhere(in Input, x exposures, match func(universe.Instrument) bool) decimal.Decimal {
	sum := decimal.Zero
	for id, value := range x.byID {
		if match(in.Instruments[id]) {
			sum = sum.Add(value)
		}
	}
	return sum
}

func copyHoldings(source map[string]int64) map[string]int64 {
	copied := make(map[string]int64, len(source)+1)
	for id, quantity := range source {
		copied[id] = quantity
	}
	return copied
}
