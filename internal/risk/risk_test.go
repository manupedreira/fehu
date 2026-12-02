package risk

import (
	"errors"
	"math"
	"testing"

	"github.com/manupedreira/fehu/internal/config"
)

func alternating(days int, move float64) []float64 {
	closes := []float64{100}
	for i := 1; i < days; i++ {
		factor := 1 + move
		if i%2 == 0 {
			factor = 1 - move
		}
		closes = append(closes, closes[i-1]*factor)
	}
	return closes
}

func TestVolatilityOfAlternatingMoves(t *testing.T) {
	got, err := AnnualisedVolatilityPct(alternating(120, 0.01))
	if err != nil {
		t.Fatal(err)
	}
	want := 0.01 * math.Sqrt(252) * 100
	if math.Abs(got-want) > 0.5 {
		t.Errorf("volatility = %.2f, want about %.2f", got, want)
	}
}

func TestFlatPricesHaveNoVolatility(t *testing.T) {
	flat := make([]float64, 100)
	for i := range flat {
		flat[i] = 50
	}
	got, err := AnnualisedVolatilityPct(flat)
	if err != nil || got != 0 {
		t.Fatalf("got %v, %v; want 0 and no error", got, err)
	}
}

func TestShortHistoryIsRejected(t *testing.T) {
	if _, err := AnnualisedVolatilityPct(alternating(30, 0.01)); !errors.Is(err, ErrNotEnoughHistory) {
		t.Fatalf("got %v, want ErrNotEnoughHistory", err)
	}
}

func TestClassBoundaries(t *testing.T) {
	bands := config.Default().Risk.VolatilityBands
	cases := []struct {
		volatility float64
		want       int
	}{
		{0.1, 1}, {0.5, 2}, {4.9, 2}, {5, 3}, {11.9, 3}, {12, 4},
		{19.9, 4}, {20, 5}, {29.9, 5}, {30, 6}, {79.9, 6}, {80, 7}, {250, 7},
	}
	for _, c := range cases {
		if got := Class(c.volatility, bands); got != c.want {
			t.Errorf("Class(%v) = %d, want %d", c.volatility, got, c.want)
		}
	}
}

func TestAlternatingSeriesIsClassFour(t *testing.T) {
	vol, err := AnnualisedVolatilityPct(alternating(120, 0.01))
	if err != nil {
		t.Fatal(err)
	}
	if got := Class(vol, config.Default().Risk.VolatilityBands); got != 4 {
		t.Errorf("class = %d, want 4 (volatility %.1f%%)", got, vol)
	}
}
