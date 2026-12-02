package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/ledger"
	"github.com/manupedreira/fehu/internal/rules"
)

type PositionReview struct {
	InstrumentID     string `json:"instrumentId"`
	Action           string `json:"action"` // HOLD, REDUCE or SELL
	Quantity         *int64 `json:"quantity,omitempty"`
	Rationale        string `json:"rationale"`
	ThesisStillValid *bool  `json:"thesisStillValid"`
}

type NewOrder struct {
	InstrumentID string           `json:"instrumentId"`
	Side         string           `json:"side"` // BUY or SELL
	Quantity     int64            `json:"quantity"`
	OrderType    string           `json:"orderType"` // MARKET or LIMIT
	LimitPrice   *decimal.Decimal `json:"limitPrice,omitempty"`
	Thesis       string           `json:"thesis"`
	Horizon      string           `json:"horizon"`
	Confidence   float64          `json:"confidence"`
	Invalidation string           `json:"invalidation"`
}

type CashDecision struct {
	Action    string `json:"action"` // INVEST or HOLD_CASH
	Rationale string `json:"rationale"`
}

// Response is the manager's structured answer to a review.
type Response struct {
	MarketView      string           `json:"marketView"`
	PositionReviews []PositionReview `json:"positionReviews"`
	NewOrders       []NewOrder       `json:"newOrders"`
	CashDecision    CashDecision     `json:"cashDecision"`
}

// ProposedOrder is an order derived from a response, with where it came from.
type ProposedOrder struct {
	rules.Order
	Source     string // for example "positionReviews[2]" or "newOrders[0]"
	OrderType  string
	LimitPrice *decimal.Decimal
	Rationale  string // position review rationale or order thesis
	Thesis     *NewOrder
}

// Parse decodes and validates a response against the positions held. It
// returns every problem found, so the agent can fix them all in one retry.
// held maps instrument id to shares owned (only positions above zero).
func Parse(raw []byte, held map[string]int64) (Response, []ProposedOrder, []string) {
	var response Response
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&response); err != nil {
		return Response{}, nil, []string{"the response is not valid JSON for the schema: " + err.Error()}
	}

	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	var orders []ProposedOrder

	if strings.TrimSpace(response.MarketView) == "" {
		add("marketView is required")
	}

	seen := map[string]bool{}
	touched := map[string]string{} // instrument -> source of the first order, to catch conflicts
	for i, review := range response.PositionReviews {
		where := fmt.Sprintf("positionReviews[%d] (%s)", i, review.InstrumentID)
		quantityHeld, isHeld := held[review.InstrumentID]
		switch {
		case review.InstrumentID == "":
			add("%s: instrumentId is required", where)
			continue
		case !isHeld:
			add("%s: this instrument is not an open position", where)
			continue
		case seen[review.InstrumentID]:
			add("%s: the position is reviewed twice", where)
			continue
		}
		seen[review.InstrumentID] = true
		if strings.TrimSpace(review.Rationale) == "" {
			add("%s: rationale is required", where)
		}
		if review.ThesisStillValid == nil {
			add("%s: thesisStillValid is required", where)
		}
		source := fmt.Sprintf("positionReviews[%d]", i)
		switch review.Action {
		case "HOLD":
			if review.Quantity != nil {
				add("%s: HOLD takes no quantity", where)
			}
		case "SELL":
			quantity := quantityHeld
			if review.Quantity != nil {
				quantity = *review.Quantity
			}
			if quantity != quantityHeld {
				add("%s: SELL closes the whole position of %d shares; use REDUCE for a part", where, quantityHeld)
				continue
			}
			orders = append(orders, ProposedOrder{Order: rules.Order{InstrumentID: review.InstrumentID, Side: ledger.Sell, Quantity: quantity},
				Source: source, OrderType: "MARKET", Rationale: review.Rationale})
			touched[review.InstrumentID] = source
		case "REDUCE":
			if review.Quantity == nil || *review.Quantity <= 0 || *review.Quantity >= quantityHeld {
				add("%s: REDUCE needs a quantity between 1 and %d", where, quantityHeld-1)
				continue
			}
			orders = append(orders, ProposedOrder{Order: rules.Order{InstrumentID: review.InstrumentID, Side: ledger.Sell, Quantity: *review.Quantity},
				Source: source, OrderType: "MARKET", Rationale: review.Rationale})
			touched[review.InstrumentID] = source
		default:
			add("%s: action must be HOLD, REDUCE or SELL", where)
		}
	}
	var missing []string
	for id := range held {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		add("positionReviews must cover every open position; missing: %s", strings.Join(missing, ", "))
	}

	buys := 0
	for i := range response.NewOrders {
		order := &response.NewOrders[i]
		where := fmt.Sprintf("newOrders[%d] (%s)", i, order.InstrumentID)
		if order.InstrumentID == "" {
			add("%s: instrumentId is required", where)
			continue
		}
		if other, clash := touched[order.InstrumentID]; clash {
			add("%s: %s already trades this instrument; combine them", where, other)
			continue
		}
		touched[order.InstrumentID] = fmt.Sprintf("newOrders[%d]", i)
		valid := true
		fail := func(format string, args ...any) { valid = false; add(where+": "+format, args...) }

		var side ledger.Side
		switch order.Side {
		case "BUY":
			side = ledger.Buy
			buys++
		case "SELL":
			side = ledger.Sell
			if order.Quantity > held[order.InstrumentID] {
				fail("cannot sell %d shares, %d are held", order.Quantity, held[order.InstrumentID])
			}
		default:
			fail("side must be BUY or SELL")
		}
		if order.Quantity <= 0 {
			fail("quantity must be a positive whole number of shares")
		}
		switch order.OrderType {
		case "MARKET":
			if order.LimitPrice != nil {
				fail("a MARKET order takes no limitPrice")
			}
		case "LIMIT":
			if order.LimitPrice == nil || !order.LimitPrice.IsPositive() {
				fail("a LIMIT order needs a positive limitPrice")
			}
		default:
			fail("orderType must be MARKET or LIMIT")
		}
		if order.Confidence < 0 || order.Confidence > 1 {
			fail("confidence must be between 0 and 1")
		}
		if side == ledger.Buy {
			for field, value := range map[string]string{"thesis": order.Thesis, "horizon": order.Horizon, "invalidation": order.Invalidation} {
				if strings.TrimSpace(value) == "" {
					fail("%s is required for a purchase", field)
				}
			}
		}
		if valid {
			orders = append(orders, ProposedOrder{Order: rules.Order{InstrumentID: order.InstrumentID, Side: side, Quantity: order.Quantity},
				Source: fmt.Sprintf("newOrders[%d]", i), OrderType: order.OrderType, LimitPrice: order.LimitPrice,
				Rationale: order.Thesis, Thesis: order})
		}
	}

	switch response.CashDecision.Action {
	case "INVEST":
		if buys == 0 {
			add("cashDecision is INVEST but there is no BUY order; add one or choose HOLD_CASH and explain")
		}
	case "HOLD_CASH":
	default:
		add("cashDecision.action must be INVEST or HOLD_CASH")
	}
	if strings.TrimSpace(response.CashDecision.Rationale) == "" {
		add("cashDecision.rationale is required")
	}

	if len(problems) > 0 {
		return Response{}, nil, problems
	}
	return response, orders, nil
}
