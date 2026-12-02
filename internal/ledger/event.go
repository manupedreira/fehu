package ledger

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

type Type string

const (
	TypeDeposit         Type = "DEPOSIT"
	TypeOrderCreated    Type = "ORDER_CREATED"
	TypeOrderRejected   Type = "ORDER_REJECTED"
	TypeOrderFilled     Type = "ORDER_FILLED"
	TypeOrderExpired    Type = "ORDER_EXPIRED"
	TypeFee             Type = "FEE"
	TypeDividend        Type = "DIVIDEND"
	TypeCorporateAction Type = "CORPORATE_ACTION"
	TypePortfolioReset  Type = "PORTFOLIO_RESET"
)

type Side string

const (
	Buy  Side = "BUY"
	Sell Side = "SELL"
)

type Event struct {
	Seq       int64
	At        time.Time
	Portfolio string
	Type      Type
	Payload   json.RawMessage
}

type Payload interface {
	EventType() Type
}

type Deposit struct {
	AmountEUR decimal.Decimal
}

type OrderCreated struct {
	OrderID      string
	InstrumentID string
	Side         Side
	Quantity     int64
	OrderType    string
	LimitPrice   *decimal.Decimal
	PlacedAt     time.Time `json:",omitempty"`
}

type OrderRejected struct {
	OrderID string
	Reasons []string
}

type OrderExpired struct {
	OrderID string
}

type OrderFilled struct {
	OrderID      string
	InstrumentID string
	Currency     string
	Side         Side
	Quantity     int64
	Price        decimal.Decimal
	FXRate       decimal.Decimal
	GrossEUR     decimal.Decimal
	FeeEUR       decimal.Decimal
	FXCostEUR    decimal.Decimal
	QuoteRef     string
}

type Fee struct {
	AmountEUR decimal.Decimal
	Reason    string
}

type Dividend struct {
	InstrumentID             string
	Country                  string
	Currency                 string
	ExDate                   time.Time
	PayDate                  time.Time
	Quantity                 int64
	GrossNative              decimal.Decimal
	SourceWithholdingNative  decimal.Decimal
	SpanishWithholdingNative decimal.Decimal
	NetNative                decimal.Decimal
	FXRate                   decimal.Decimal
	FXCostEUR                decimal.Decimal
	NetEUR                   decimal.Decimal
}

type CorporateAction struct {
	InstrumentID string
	Kind         string
	Numerator    int64
	Denominator  int64
}

type PortfolioReset struct {
	Reason string
}

func (Deposit) EventType() Type         { return TypeDeposit }
func (OrderCreated) EventType() Type    { return TypeOrderCreated }
func (OrderRejected) EventType() Type   { return TypeOrderRejected }
func (OrderExpired) EventType() Type    { return TypeOrderExpired }
func (OrderFilled) EventType() Type     { return TypeOrderFilled }
func (Fee) EventType() Type             { return TypeFee }
func (Dividend) EventType() Type        { return TypeDividend }
func (CorporateAction) EventType() Type { return TypeCorporateAction }
func (PortfolioReset) EventType() Type  { return TypePortfolioReset }

const SplitKind = "SPLIT"

func decodePayload(t Type, raw json.RawMessage) (Payload, error) {
	var target Payload
	switch t {
	case TypeDeposit:
		target = &Deposit{}
	case TypeOrderCreated:
		target = &OrderCreated{}
	case TypeOrderRejected:
		target = &OrderRejected{}
	case TypeOrderExpired:
		target = &OrderExpired{}
	case TypeOrderFilled:
		target = &OrderFilled{}
	case TypeFee:
		target = &Fee{}
	case TypeDividend:
		target = &Dividend{}
	case TypeCorporateAction:
		target = &CorporateAction{}
	case TypePortfolioReset:
		target = &PortfolioReset{}
	default:
		return nil, fmt.Errorf("unknown event type %q", t)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return nil, fmt.Errorf("decode %s: %w", t, err)
	}
	return dereference(target), nil
}

func dereference(p Payload) Payload {
	switch v := p.(type) {
	case *Deposit:
		return *v
	case *OrderCreated:
		return *v
	case *OrderRejected:
		return *v
	case *OrderExpired:
		return *v
	case *OrderFilled:
		return *v
	case *Fee:
		return *v
	case *Dividend:
		return *v
	case *CorporateAction:
		return *v
	case *PortfolioReset:
		return *v
	}
	return p
}
