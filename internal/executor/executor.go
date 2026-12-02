// Package executor turns orders accepted by the rules engine into simulated
// trades in the ledger. Market orders fill at the current quote plus
// slippage once the exchange is open. Limit orders fill when the price
// touches the limit and expire at the end of their first session.
package executor

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/agent"
	"github.com/manupedreira/fehu/internal/config"
	"github.com/manupedreira/fehu/internal/costs"
	"github.com/manupedreira/fehu/internal/data"
	"github.com/manupedreira/fehu/internal/ledger"
	"github.com/manupedreira/fehu/internal/rules"
	"github.com/manupedreira/fehu/internal/universe"
)

// sessionSpan is longer than any supported session (8.5 hours) and shorter
// than the gap between two sessions of one exchange, so base+sessionSpan is
// always after the close of that session and before the next open.
const sessionSpan = 9 * time.Hour

type Executor struct {
	Ledger     *ledger.Ledger
	Portfolio  string
	Market     data.MarketDataProvider
	FX         data.FXProvider
	Calendar   data.MarketCalendar
	Instrument func(ctx context.Context, id string) (universe.Instrument, error)
	Config     config.Config
	Now        func() time.Time
}

// Outcome describes what happened to one order.
type Outcome struct {
	OrderID      string
	InstrumentID string
	Side         ledger.Side
	Quantity     int64
	Status       string // PENDING, REJECTED, FILLED or EXPIRED
	Price        decimal.Decimal
	TotalEUR     decimal.Decimal
	Reasons      []string
}

// Submit records the accepted orders as pending and the refused ones as
// rejected, with their reasons. decisions must match orders one to one.
func (e *Executor) Submit(ctx context.Context, reviewID string, orders []agent.ProposedOrder, decisions []rules.Decision) ([]Outcome, error) {
	now := e.Now()
	var out []Outcome
	for i, order := range orders {
		id := fmt.Sprintf("%s-%d", reviewID, i)
		outcome := Outcome{OrderID: id, InstrumentID: order.InstrumentID, Side: order.Side, Quantity: order.Quantity}
		if decisions[i].Accepted() {
			created := ledger.OrderCreated{OrderID: id, InstrumentID: order.InstrumentID, Side: order.Side,
				Quantity: order.Quantity, OrderType: order.OrderType, LimitPrice: order.LimitPrice, PlacedAt: now}
			if _, err := e.Ledger.Append(ctx, now, e.Portfolio, created); err != nil {
				return out, fmt.Errorf("place %s: %w", id, err)
			}
			outcome.Status = "PENDING"
		} else {
			for _, v := range decisions[i].Violations {
				outcome.Reasons = append(outcome.Reasons, v.Code+": "+v.Message)
			}
			if _, err := e.Ledger.Append(ctx, now, e.Portfolio, ledger.OrderRejected{OrderID: id, Reasons: outcome.Reasons}); err != nil {
				return out, fmt.Errorf("reject %s: %w", id, err)
			}
			outcome.Status = "REJECTED"
		}
		out = append(out, outcome)
	}
	return out, nil
}

// Process looks at every pending order and fills or expires those that are
// due. It is safe to call often: the review runner calls it after each review
// and the watcher on every tick.
func (e *Executor) Process(ctx context.Context) ([]Outcome, error) {
	now := e.Now()
	pending := e.Ledger.State(e.Portfolio).Pending
	ids := make([]string, 0, len(pending))
	for id := range pending {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var out []Outcome
	var errs []error
	for _, id := range ids {
		outcome, err := e.process(ctx, now, pending[id])
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
			continue
		}
		if outcome != nil {
			out = append(out, *outcome)
		}
	}
	return out, errors.Join(errs...)
}

func (e *Executor) process(ctx context.Context, now time.Time, order ledger.OrderCreated) (*Outcome, error) {
	instrument, err := e.Instrument(ctx, order.InstrumentID)
	if err != nil {
		return nil, err
	}
	base := Outcome{OrderID: order.OrderID, InstrumentID: order.InstrumentID, Side: order.Side, Quantity: order.Quantity}
	limit := order.OrderType == "LIMIT" && order.LimitPrice != nil

	if limit && now.After(e.expiry(instrument.Exchange, order)) {
		if _, err := e.Ledger.Append(ctx, now, e.Portfolio, ledger.OrderExpired{OrderID: order.OrderID}); err != nil {
			return nil, err
		}
		base.Status = "EXPIRED"
		base.Reasons = []string{"limit price not reached during its session"}
		return &base, nil
	}
	if !e.Calendar.IsOpen(instrument.Exchange, now) {
		return nil, nil
	}

	quote, err := e.Market.Quote(ctx, order.InstrumentID)
	if err != nil {
		return nil, fmt.Errorf("no quote: %w", err)
	}
	if quote.Currency == "" {
		quote.Currency = instrument.Currency
	}
	price, ok := e.fillPrice(order, quote.Price, limit)
	if !ok {
		return nil, nil // limit not touched yet
	}
	fx := decimal.NewFromInt(1)
	if quote.Currency != e.Config.BaseCurrency {
		if fx, err = e.FX.Rate(ctx, quote.Currency, now); err != nil {
			return nil, fmt.Errorf("no FX rate for %s: %w", quote.Currency, err)
		}
	}

	state := e.Ledger.State(e.Portfolio)
	priced, err := costs.New(e.Config).Trade(costs.TradeInput{
		Side: costs.Side(order.Side), ISIN: instrument.ISIN, Quantity: order.Quantity, Price: price,
		Currency: quote.Currency, FXRate: fx, TradesInPeriod: e.tradesThisMonth(state, now),
	})
	if err != nil {
		return nil, err
	}
	filled := ledger.OrderFilled{
		OrderID: order.OrderID, InstrumentID: order.InstrumentID, Currency: quote.Currency, Side: order.Side,
		Quantity: order.Quantity, Price: price, FXRate: fx, GrossEUR: priced.GrossEUR, FeeEUR: priced.FeeEUR,
		FXCostEUR: priced.FXCostEUR,
		QuoteRef:  fmt.Sprintf("quote %s delayed %dm", quote.At.UTC().Format(time.RFC3339), int(quote.Delay.Minutes())),
	}
	if _, err := e.Ledger.Append(ctx, now, e.Portfolio, filled); err != nil {
		if errors.Is(err, ledger.ErrInsufficientCash) || errors.Is(err, ledger.ErrInsufficientShares) {
			reason := "no longer fillable at the market price: " + err.Error()
			if _, rerr := e.Ledger.Append(ctx, now, e.Portfolio, ledger.OrderRejected{OrderID: order.OrderID, Reasons: []string{reason}}); rerr != nil {
				return nil, rerr
			}
			base.Status, base.Reasons = "REJECTED", []string{reason}
			return &base, nil
		}
		return nil, err
	}
	base.Status, base.Price = "FILLED", price
	base.TotalEUR = priced.CashEUR
	return &base, nil
}

// fillPrice applies slippage and the limit. The bool is false when a limit
// order's price has not been touched.
func (e *Executor) fillPrice(order ledger.OrderCreated, quote decimal.Decimal, limit bool) (decimal.Decimal, bool) {
	slip := decimal.NewFromFloat(e.Config.Costs.SimulatedSlippageRate)
	one := decimal.NewFromInt(1)
	price := quote.Mul(one.Add(slip))
	if order.Side == ledger.Sell {
		price = quote.Mul(one.Sub(slip))
	}
	if limit {
		l := *order.LimitPrice
		if order.Side == ledger.Buy {
			if quote.GreaterThan(l) {
				return decimal.Zero, false
			}
			price = decimal.Min(price, l)
		} else {
			if quote.LessThan(l) {
				return decimal.Zero, false
			}
			price = decimal.Max(price, l)
		}
	}
	return price.Round(4), true
}

// expiry is when a limit order stops being valid: the end of the session in
// which it was placed, or of the next one if placed while the exchange was closed.
func (e *Executor) expiry(exchange string, order ledger.OrderCreated) time.Time {
	placed := order.PlacedAt
	if placed.IsZero() {
		return time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC) // order without a timestamp: never expires here
	}
	base := placed
	if !e.Calendar.IsOpen(exchange, placed) {
		base = e.Calendar.NextOpen(exchange, placed)
	}
	return base.Add(sessionSpan)
}

func (e *Executor) tradesThisMonth(state *ledger.State, now time.Time) int {
	n := 0
	for _, t := range state.FillTimes {
		if t.Year() == now.Year() && t.Month() == now.Month() {
			n++
		}
	}
	return n
}
