package configtest

import (
	"github.com/manupedreira/fehu/internal/config"
	"github.com/manupedreira/fehu/internal/universe"
)

func Standard() config.Config {
	cfg := config.WithTechnicalDefaults()
	cfg.Timezone = "Europe/Madrid"
	cfg.BaseCurrency = "EUR"
	cfg.Mandate = config.Mandate{
		MonthlyDeposit:                  1000,
		MinAnnualReturnPct:              9,
		BenchmarkISIN:                   "TEST-BENCHMARK-ISIN",
		MaxCashPctBeforeJustification:   20,
		InvestDepositWithinBusinessDays: 5,
		IdleBusinessDaysBeforeAlert:     10,
		IdleBenchmarkMovePct:            3,
	}
	cfg.Risk = config.Risk{
		MaxPortfolioRiskClass:      4,
		MaxPositionPct:             10,
		MaxHighRiskPositionPct:     5,
		HighRiskFromClass:          6,
		MaxSectorPct:               30,
		CountryPointsOverBenchmark: 15,
	}
	cfg.TradeQuota = config.TradeQuota{MaxPerDay: 5, MaxScheduled: 3}
	cfg.Costs = config.Costs{
		Brokerage:                  config.FeeSchedule{Fixed: 3, Rate: 0.001, Cap: 20},
		ReducedBrokerage:           &config.FeeSchedule{Fixed: 1.5, Rate: 0.0005, Cap: 20},
		ReducedBrokerageFromTrades: 15,
		BrokerageCapBelowAmount:    50_000,
		FXConversionRate:           0.005,
		SimulatedSlippageRate:      0.0005,
	}
	cfg.Withholding = config.Withholding{
		SpanishRate: 0.19,
		ByCountry: map[string]float64{
			"ES": 0.19, "US": 0.15, "UK": 0, "DE": 0.26375,
			"FR": 0.25, "NL": 0.15, "IT": 0.26, "PT": 0.25,
		},
	}
	cfg.Schedule = config.Schedule{
		MorningReport:       "08:00",
		Reviews:             []string{"08:30", "15:00", "22:30"},
		WatcherFrom:         "09:00",
		WatcherTo:           "22:00",
		WatcherEveryMinutes: 10,
		WeeklyScreening:     "SUN 22:00",
	}
	cfg.Triggers = config.Triggers{
		PositionMovePct:     5,
		PositionMoveStdDevs: 3,
		BenchmarkMovePct:    3,
		NewsSeverityLevel:   3,
	}
	return cfg
}

func StandardFilter() universe.Filter {
	return universe.Filter{
		Exchanges: []string{"MC", "XETRA", "PA", "AS", "LS", "MI", "LSE", "NYSE", "NASDAQ"},
		Types:     []universe.Type{universe.Stock, universe.ETF, universe.ETC, universe.ETN},
	}
}
