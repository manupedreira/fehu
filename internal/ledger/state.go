package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

var (
	ErrInsufficientCash   = errors.New("insufficient cash")
	ErrInsufficientShares = errors.New("insufficient shares")
	ErrUnknownOrder       = errors.New("unknown order")
	ErrDuplicateOrder     = errors.New("duplicate order")
	ErrOrderMismatch      = errors.New("fill does not match its order")
	ErrOutOfOrder         = errors.New("event is older than the last event")
	ErrInvalidEvent       = errors.New("invalid event")
)

type QtyPoint struct {
	At       time.Time
	Quantity int64
}

type Lot struct {
	OpenedAt         time.Time
	Quantity         int64
	OriginalQuantity int64
	PriceNative      decimal.Decimal
	FXRate           decimal.Decimal
	CostEUR          decimal.Decimal
}

type Position struct {
	InstrumentID    string
	Currency        string
	Lots            []Lot
	DividendsNetEUR decimal.Decimal
	History         []QtyPoint
}

func (p *Position) Quantity() int64 {
	var total int64
	for _, lot := range p.Lots {
		total += lot.Quantity
	}
	return total
}

type Realisation struct {
	At             time.Time
	InstrumentID   string
	Quantity       int64
	ProceedsEUR    decimal.Decimal
	CostBasisEUR   decimal.Decimal
	GainEUR        decimal.Decimal
	PriceEffectEUR decimal.Decimal
	FXEffectEUR    decimal.Decimal
	CostsEUR       decimal.Decimal
}

type State struct {
	Portfolio      string
	Cash           decimal.Decimal
	DepositsEUR    decimal.Decimal
	FeesPaidEUR    decimal.Decimal
	FXCostsPaidEUR decimal.Decimal
	Positions      map[string]*Position
	Pending        map[string]OrderCreated
	FillTimes      []time.Time
	Realisations   []Realisation
	LastEventAt    time.Time
}

func NewState(portfolio string) *State {
	return &State{
		Portfolio: portfolio,
		Positions: map[string]*Position{},
		Pending:   map[string]OrderCreated{},
	}
}

func (s *State) Snapshot() []byte {
	data, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return data
}

func (s *State) Clone() *State {
	clone := NewState(s.Portfolio)
	if err := json.Unmarshal(s.Snapshot(), clone); err != nil {
		panic(err)
	}
	if clone.Positions == nil {
		clone.Positions = map[string]*Position{}
	}
	if clone.Pending == nil {
		clone.Pending = map[string]OrderCreated{}
	}
	return clone
}

func (s *State) QuantityAt(instrumentID string, at time.Time) int64 {
	position, ok := s.Positions[instrumentID]
	if !ok {
		return 0
	}
	var quantity int64
	for _, point := range position.History {
		if !point.At.Before(at) {
			break
		}
		quantity = point.Quantity
	}
	return quantity
}

func (s *State) FillsOn(day time.Time, loc *time.Location) int {
	year, month, date := day.In(loc).Date()
	count := 0
	for _, filled := range s.FillTimes {
		y, m, d := filled.In(loc).Date()
		if y == year && m == month && d == date {
			count++
		}
	}
	return count
}

func (s *State) PendingCount() int {
	return len(s.Pending)
}

func (s *State) Apply(at time.Time, payload Payload) error {
	at = at.UTC()
	if at.Before(s.LastEventAt) {
		return fmt.Errorf("%w: %s < %s", ErrOutOfOrder, at, s.LastEventAt)
	}

	var err error
	switch p := payload.(type) {
	case Deposit:
		err = s.applyDeposit(p)
	case OrderCreated:
		err = s.applyOrderCreated(p)
	case OrderRejected:
		delete(s.Pending, p.OrderID)
	case OrderExpired:
		err = s.applyOrderExpired(p)
	case OrderFilled:
		err = s.applyFill(at, p)
	case Fee:
		err = s.applyFee(p)
	case Dividend:
		err = s.applyDividend(at, p)
	case CorporateAction:
		err = s.applyCorporateAction(at, p)
	case PortfolioReset:
		*s = *NewState(s.Portfolio)
	default:
		err = fmt.Errorf("%w: unsupported payload %T", ErrInvalidEvent, payload)
	}
	if err != nil {
		return err
	}
	s.LastEventAt = at
	return nil
}

func (s *State) applyDeposit(p Deposit) error {
	if !p.AmountEUR.IsPositive() {
		return fmt.Errorf("%w: deposit must be positive", ErrInvalidEvent)
	}
	s.Cash = s.Cash.Add(p.AmountEUR)
	s.DepositsEUR = s.DepositsEUR.Add(p.AmountEUR)
	return nil
}

func (s *State) applyOrderCreated(p OrderCreated) error {
	if p.Quantity <= 0 || p.OrderID == "" || p.InstrumentID == "" {
		return fmt.Errorf("%w: incomplete order", ErrInvalidEvent)
	}
	if _, exists := s.Pending[p.OrderID]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateOrder, p.OrderID)
	}
	s.Pending[p.OrderID] = p
	return nil
}

func (s *State) applyOrderExpired(p OrderExpired) error {
	if _, ok := s.Pending[p.OrderID]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknownOrder, p.OrderID)
	}
	delete(s.Pending, p.OrderID)
	return nil
}

func (s *State) applyFee(p Fee) error {
	if !p.AmountEUR.IsPositive() {
		return fmt.Errorf("%w: fee must be positive", ErrInvalidEvent)
	}
	if s.Cash.LessThan(p.AmountEUR) {
		return ErrInsufficientCash
	}
	s.Cash = s.Cash.Sub(p.AmountEUR)
	s.FeesPaidEUR = s.FeesPaidEUR.Add(p.AmountEUR)
	return nil
}

func (s *State) applyFill(at time.Time, p OrderFilled) error {
	order, ok := s.Pending[p.OrderID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownOrder, p.OrderID)
	}
	if order.InstrumentID != p.InstrumentID || order.Side != p.Side || order.Quantity != p.Quantity {
		return fmt.Errorf("%w: %s", ErrOrderMismatch, p.OrderID)
	}
	if !p.Price.IsPositive() || !p.FXRate.IsPositive() {
		return fmt.Errorf("%w: price and FX rate must be positive", ErrInvalidEvent)
	}

	switch p.Side {
	case Buy:
		if err := s.fillBuy(at, p); err != nil {
			return err
		}
	case Sell:
		if err := s.fillSell(at, p); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: side %q", ErrInvalidEvent, p.Side)
	}

	s.FeesPaidEUR = s.FeesPaidEUR.Add(p.FeeEUR)
	s.FXCostsPaidEUR = s.FXCostsPaidEUR.Add(p.FXCostEUR)
	s.FillTimes = append(s.FillTimes, at)
	delete(s.Pending, p.OrderID)
	return nil
}

func (s *State) fillBuy(at time.Time, p OrderFilled) error {
	total := p.GrossEUR.Add(p.FeeEUR).Add(p.FXCostEUR)
	if s.Cash.LessThan(total) {
		return fmt.Errorf("%w: need %s, have %s", ErrInsufficientCash, total, s.Cash)
	}
	position := s.Positions[p.InstrumentID]
	if position == nil {
		position = &Position{InstrumentID: p.InstrumentID, Currency: p.Currency}
	}
	if position.Currency != p.Currency {
		return fmt.Errorf("%w: currency changed for %s", ErrOrderMismatch, p.InstrumentID)
	}

	s.Cash = s.Cash.Sub(total)
	position.Lots = append(position.Lots, Lot{
		OpenedAt:         at,
		Quantity:         p.Quantity,
		OriginalQuantity: p.Quantity,
		PriceNative:      p.Price,
		FXRate:           p.FXRate,
		CostEUR:          total,
	})
	position.History = append(position.History, QtyPoint{At: at, Quantity: position.Quantity()})
	s.Positions[p.InstrumentID] = position
	return nil
}

func (s *State) fillSell(at time.Time, p OrderFilled) error {
	position := s.Positions[p.InstrumentID]
	if position == nil || position.Quantity() < p.Quantity {
		return fmt.Errorf("%w: %s", ErrInsufficientShares, p.InstrumentID)
	}

	net := p.GrossEUR.Sub(p.FeeEUR).Sub(p.FXCostEUR)
	s.Cash = s.Cash.Add(net)
	s.consumeFIFO(at, position, p, net)
	position.History = append(position.History, QtyPoint{At: at, Quantity: position.Quantity()})
	return nil
}

func (s *State) OpenPositions() []*Position {
	var open []*Position
	for _, position := range s.Positions {
		if position.Quantity() > 0 {
			open = append(open, position)
		}
	}
	return open
}

func (s *State) consumeFIFO(at time.Time, position *Position, p OrderFilled, net decimal.Decimal) {
	remaining := p.Quantity
	allocated := decimal.Zero

	for remaining > 0 {
		lot := &position.Lots[0]
		take := min(lot.Quantity, remaining)

		proceeds := net.Mul(decimal.NewFromInt(take)).DivRound(decimal.NewFromInt(p.Quantity), 2)
		if take == remaining {
			proceeds = net.Sub(allocated)
		}
		allocated = allocated.Add(proceeds)

		cost := lot.CostEUR
		if take != lot.Quantity {
			cost = lot.CostEUR.Mul(decimal.NewFromInt(take)).DivRound(decimal.NewFromInt(lot.Quantity), 2)
		}

		qty := decimal.NewFromInt(take)
		priceEffect := p.Price.Sub(lot.PriceNative).Mul(qty).Mul(lot.FXRate).Round(2)
		fxEffect := p.Price.Mul(qty).Mul(p.FXRate.Sub(lot.FXRate)).Round(2)
		gain := proceeds.Sub(cost)

		s.Realisations = append(s.Realisations, Realisation{
			At:             at,
			InstrumentID:   p.InstrumentID,
			Quantity:       take,
			ProceedsEUR:    proceeds,
			CostBasisEUR:   cost,
			GainEUR:        gain,
			PriceEffectEUR: priceEffect,
			FXEffectEUR:    fxEffect,
			CostsEUR:       priceEffect.Add(fxEffect).Sub(gain),
		})

		lot.CostEUR = lot.CostEUR.Sub(cost)
		lot.Quantity -= take
		remaining -= take
		if lot.Quantity == 0 {
			position.Lots = position.Lots[1:]
		}
	}
}

func (s *State) applyDividend(at time.Time, p Dividend) error {
	position := s.Positions[p.InstrumentID]
	if position == nil {
		return fmt.Errorf("%w: no position in %s", ErrInvalidEvent, p.InstrumentID)
	}
	if held := s.QuantityAt(p.InstrumentID, p.ExDate); held != p.Quantity {
		return fmt.Errorf("%w: dividend quantity %d, held on ex-date %d", ErrInvalidEvent, p.Quantity, held)
	}
	if !p.NetEUR.IsPositive() {
		return fmt.Errorf("%w: net dividend must be positive", ErrInvalidEvent)
	}
	s.Cash = s.Cash.Add(p.NetEUR)
	s.FXCostsPaidEUR = s.FXCostsPaidEUR.Add(p.FXCostEUR)
	position.DividendsNetEUR = position.DividendsNetEUR.Add(p.NetEUR)
	return nil
}

func (s *State) applyCorporateAction(at time.Time, p CorporateAction) error {
	if p.Kind != SplitKind || p.Numerator <= 0 || p.Denominator <= 0 {
		return fmt.Errorf("%w: unsupported corporate action", ErrInvalidEvent)
	}
	position := s.Positions[p.InstrumentID]
	if position == nil {
		return fmt.Errorf("%w: no position in %s", ErrInvalidEvent, p.InstrumentID)
	}
	for _, lot := range position.Lots {
		if (lot.Quantity*p.Numerator)%p.Denominator != 0 ||
			(lot.OriginalQuantity*p.Numerator)%p.Denominator != 0 {
			return fmt.Errorf("%w: split %d:%d leaves a fractional lot", ErrInvalidEvent, p.Numerator, p.Denominator)
		}
	}

	num, den := decimal.NewFromInt(p.Numerator), decimal.NewFromInt(p.Denominator)
	for i := range position.Lots {
		lot := &position.Lots[i]
		lot.Quantity = lot.Quantity * p.Numerator / p.Denominator
		lot.OriginalQuantity = lot.OriginalQuantity * p.Numerator / p.Denominator
		lot.PriceNative = lot.PriceNative.Mul(den).Div(num)
	}
	position.History = append(position.History, QtyPoint{At: at, Quantity: position.Quantity()})
	return nil
}
