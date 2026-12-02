package config

import (
	"errors"
	"fmt"
	"math"
	"time"
)

type FeeSchedule struct {
	Fixed float64
	Rate  float64
	Cap   float64
}

type VolatilityBand struct {
	RiskClass int
	UpToPct   float64
}

type Mandate struct {
	MonthlyDeposit                  float64
	MinAnnualReturnPct              float64
	BenchmarkISIN                   string
	MaxCashPctBeforeJustification   float64
	InvestDepositWithinBusinessDays int
	IdleBusinessDaysBeforeAlert     int
	IdleBenchmarkMovePct            float64
}

type Risk struct {
	MaxPortfolioRiskClass      float64
	MaxPositionPct             float64
	MaxHighRiskPositionPct     float64
	HighRiskFromClass          int
	MaxSectorPct               float64
	CountryPointsOverBenchmark float64
	VolatilityBands            []VolatilityBand
}

type TradeQuota struct {
	MaxPerDay    int
	MaxScheduled int
}

type Costs struct {
	Brokerage                  FeeSchedule
	ReducedBrokerage           *FeeSchedule
	UseReducedBrokerage        bool
	ReducedBrokerageFromTrades int
	BrokerageCapBelowAmount    float64
	FXConversionRate           float64
	NoCommissionBuyISINs       []string
	SimulatedSlippageRate      float64
}

type Withholding struct {
	SpanishRate float64
	ByCountry   map[string]float64
}

type Schedule struct {
	MorningReport       string
	Reviews             []string
	WatcherFrom         string
	WatcherTo           string
	WatcherEveryMinutes int
	WeeklyScreening     string
}

type Triggers struct {
	PositionMovePct     float64
	PositionMoveStdDevs float64
	BenchmarkMovePct    float64
	NewsSeverityLevel   int
}

type Recovery struct {
	MaxMissedReviewAge time.Duration
}

type Agent struct {
	MaxSchemaRetries     int
	MaxRuleRetries       int
	RecentJournalEntries int
	MinCandidates        int
	MaxCandidates        int
	MaxTokensPerReview   int
}

type Config struct {
	Timezone     string
	BaseCurrency string
	Mandate      Mandate
	Risk         Risk
	TradeQuota   TradeQuota
	Costs        Costs
	Withholding  Withholding
	Schedule     Schedule
	Triggers     Triggers
	Recovery     Recovery
	Agent        Agent
}

func Default() Config {
	return Config{
		Timezone:     "Europe/Madrid",
		BaseCurrency: "EUR",
		Mandate: Mandate{
			MonthlyDeposit:                  1000,
			MinAnnualReturnPct:              9,
			MaxCashPctBeforeJustification:   20,
			InvestDepositWithinBusinessDays: 5,
			IdleBusinessDaysBeforeAlert:     10,
			IdleBenchmarkMovePct:            3,
		},
		Risk: Risk{
			MaxPortfolioRiskClass:      4,
			MaxPositionPct:             10,
			MaxHighRiskPositionPct:     5,
			HighRiskFromClass:          6,
			MaxSectorPct:               30,
			CountryPointsOverBenchmark: 15,
			VolatilityBands: []VolatilityBand{
				{1, 0.5}, {2, 5}, {3, 12}, {4, 20}, {5, 30}, {6, 80}, {7, math.Inf(1)},
			},
		},
		TradeQuota: TradeQuota{MaxPerDay: 5, MaxScheduled: 3},
		Costs: Costs{
			Brokerage:                  FeeSchedule{Fixed: 3, Rate: 0.001, Cap: 20},
			ReducedBrokerage:           &FeeSchedule{Fixed: 1.5, Rate: 0.0005, Cap: 20},
			UseReducedBrokerage:        false,
			ReducedBrokerageFromTrades: 15,
			BrokerageCapBelowAmount:    50_000,
			FXConversionRate:           0.005,
			SimulatedSlippageRate:      0.0005,
		},
		Withholding: Withholding{
			SpanishRate: 0.19,
			ByCountry: map[string]float64{
				"ES": 0.19, "US": 0.15, "UK": 0, "DE": 0.26375,
				"FR": 0.25, "NL": 0.15, "IT": 0.26, "PT": 0.25,
			},
		},
		Schedule: Schedule{
			MorningReport:       "08:00",
			Reviews:             []string{"08:30", "15:00", "22:30"},
			WatcherFrom:         "09:00",
			WatcherTo:           "22:00",
			WatcherEveryMinutes: 10,
			WeeklyScreening:     "SUN 22:00",
		},
		Triggers: Triggers{
			PositionMovePct:     5,
			PositionMoveStdDevs: 3,
			BenchmarkMovePct:    3,
			NewsSeverityLevel:   3,
		},
		Recovery: Recovery{MaxMissedReviewAge: 2 * time.Hour},
		Agent: Agent{
			MaxSchemaRetries:     2,
			MaxRuleRetries:       2,
			RecentJournalEntries: 10,
			MinCandidates:        20,
			MaxCandidates:        30,
			MaxTokensPerReview:   200_000,
		},
	}
}

func (c Config) Validate() error {
	var errs []error
	check := func(ok bool, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}

	if _, err := time.LoadLocation(c.Timezone); err != nil {
		errs = append(errs, fmt.Errorf("timezone: %w", err))
	}
	check(c.Mandate.MonthlyDeposit > 0, "mandate.monthlyDeposit must be positive")
	check(c.TradeQuota.MaxPerDay > 0, "tradeQuota.maxPerDay must be positive")
	check(c.TradeQuota.MaxScheduled > 0 && c.TradeQuota.MaxScheduled < c.TradeQuota.MaxPerDay,
		"tradeQuota.maxScheduled must be between 1 and maxPerDay-1 to leave a reserve")
	check(c.Risk.MaxPortfolioRiskClass >= 1 && c.Risk.MaxPortfolioRiskClass <= 7,
		"risk.maxPortfolioRiskClass must be within 1..7")
	check(c.Risk.MaxHighRiskPositionPct <= c.Risk.MaxPositionPct,
		"risk.maxHighRiskPositionPct cannot exceed maxPositionPct")
	check(c.Agent.MinCandidates <= c.Agent.MaxCandidates, "agent candidate range is inverted")
	check(len(c.Schedule.Reviews) > 0, "schedule.reviews must not be empty")

	for i, band := range c.Risk.VolatilityBands {
		check(band.RiskClass == i+1, "risk.volatilityBands[%d] must be class %d", i, i+1)
		if i > 0 {
			check(band.UpToPct > c.Risk.VolatilityBands[i-1].UpToPct,
				"risk.volatilityBands must be ascending at index %d", i)
		}
	}
	check(len(c.Risk.VolatilityBands) == 7, "risk.volatilityBands must define the 7 classes")

	for country, rate := range c.Withholding.ByCountry {
		check(rate >= 0 && rate <= 1, "withholding rate for %s must be within 0..1", country)
	}

	return errors.Join(errs...)
}
