package risk

import (
	"errors"
	"math"
)

const (
	tradingDaysPerYear = 252
	minReturns         = 60
)

var ErrNotEnoughHistory = errors.New("not enough price history to estimate volatility")

var priipsUpperBoundsPct = [...]float64{0.5, 5, 12, 20, 30, 80}

func AnnualisedVolatilityPct(closes []float64) (float64, error) {
	if len(closes) < minReturns+1 {
		return 0, ErrNotEnoughHistory
	}

	returns := make([]float64, 0, len(closes)-1)
	for i := 1; i < len(closes); i++ {
		if closes[i-1] <= 0 {
			return 0, errors.New("closing prices must be positive")
		}
		returns = append(returns, closes[i]/closes[i-1]-1)
	}

	var sum float64
	for _, r := range returns {
		sum += r
	}
	mean := sum / float64(len(returns))

	var squares float64
	for _, r := range returns {
		squares += (r - mean) * (r - mean)
	}
	stdDev := math.Sqrt(squares / float64(len(returns)-1))
	return stdDev * math.Sqrt(tradingDaysPerYear) * 100, nil
}

func Class(volatilityPct float64) int {
	for class, upperBound := range priipsUpperBoundsPct {
		if volatilityPct < upperBound {
			return class + 1
		}
	}
	return len(priipsUpperBoundsPct) + 1
}
