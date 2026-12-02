// Command screencheck runs the quantitative screen once over a small sample
// universe using Yahoo data and ECB rates, and prints the ranking. The sample
// is only for checking that the screen works on real data; it is not a
// recommendation and not the user's universe.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/manupedreira/fehu/internal/config"
	"github.com/manupedreira/fehu/internal/data/ecb"
	"github.com/manupedreira/fehu/internal/data/yahoo"
	"github.com/manupedreira/fehu/internal/screen"
	"github.com/manupedreira/fehu/internal/universe"
)

func main() {
	cfg := config.WithTechnicalDefaults()
	cfg.Agent.MinCandidates, cfg.Agent.MaxCandidates = 5, 10
	cfg.Screen.MinDailyTradedValue = 500_000
	cfg.Screen.MaxSharePerCountryPct = 40

	sample := []struct{ id, country, sector, currency string }{
		{"SAN.MC", "ES", "Banks", "EUR"}, {"ITX.MC", "ES", "Retail", "EUR"}, {"IBE.MC", "ES", "Utilities", "EUR"},
		{"SAP.XETRA", "DE", "Software", "EUR"}, {"SIE.XETRA", "DE", "Industrials", "EUR"},
		{"ASML.AS", "NL", "Semiconductors", "EUR"}, {"MC.PA", "FR", "Luxury", "EUR"}, {"TTE.PA", "FR", "Energy", "EUR"},
		{"ENEL.MI", "IT", "Utilities", "EUR"}, {"AAPL.US", "US", "Technology", "USD"}, {"MSFT.US", "US", "Software", "USD"},
		{"JNJ.US", "US", "Healthcare", "USD"}, {"SHEL.LSE", "UK", "Energy", "GBP"}, {"NOPE.MC", "ES", "Test", "EUR"},
	}
	var instruments []universe.Instrument
	for _, s := range sample {
		instruments = append(instruments, universe.Instrument{ID: s.id, ISIN: "X-" + s.id, Country: s.country,
			Sector: s.sector, Currency: s.currency, Type: universe.Stock})
	}

	s := screen.Screener{History: yahoo.New(), FX: ecb.New(), Config: cfg}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	result, err := s.Run(ctx, instruments, time.Now())
	if err != nil {
		fmt.Println("screen failed:", err)
		os.Exit(1)
	}
	fmt.Printf("%-10s %-3s %5s %5s %8s %8s %8s %7s %6s\n", "ID", "CTR", "CLASS", "VOL%", "12M%", "MOM%", "MAXDD%", "EUR/DAY", "SCORE")
	for _, m := range result.Candidates {
		fmt.Printf("%-10s %-3s %5d %5.1f %8.1f %8.1f %8.1f %7.1fM %6.2f\n", m.Instrument.ID, m.Instrument.Country,
			m.RiskClass, m.VolatilityPct, m.Return12MPct, m.MomentumPct, m.MaxDrawdownPct, m.DailyValueEUR/1e6, m.Score)
	}
	fmt.Printf("\n%d candidates, short=%v, %d excluded\n", len(result.Candidates), result.Short, len(result.Excluded))
	for _, e := range result.Excluded {
		fmt.Printf("  excluded %-10s %s\n", e.InstrumentID, e.Reason)
	}
}
