package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"time"
)

var ErrNotFound = errors.New("configuration file not found")

type FeeSchedule struct {
	Fixed float64
	Rate  float64
	Cap   float64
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
	MaxMissedReviewAgeMinutes int
}

type Agent struct {
	MaxSchemaRetries     int
	MaxRuleRetries       int
	RecentJournalEntries int
	MinCandidates        int
	MaxCandidates        int
	MaxTokensPerReview   int
	Command              []string // program and arguments that start the agent; empty until the user sets one
	TimeoutMinutes       int
}

// Screen tunes the weekly quantitative screen. Zero means "no limit" for the
// user-defined fields; the technical fields have defaults.
type Screen struct {
	LookbackDays          int     // calendar days of history requested
	MinBars               int     // fewer daily bars than this excludes the instrument
	Workers               int     // concurrent history requests
	MaxRiskClass          int     // 0 = any class may be a candidate
	MinDailyTradedValue   float64 // average daily traded value in EUR, 0 = no filter
	MaxSharePerCountryPct float64 // cap of candidates per country, 0 = no cap
	MaxSharePerSectorPct  float64 // cap of candidates per sector, 0 = no cap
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
	Screen       Screen
}

func WithTechnicalDefaults() Config {
	return Config{
		Recovery: Recovery{MaxMissedReviewAgeMinutes: 120},
		Screen:   Screen{LookbackDays: 400, MinBars: 240, Workers: 4},
		Agent: Agent{
			MaxSchemaRetries:     2,
			MaxRuleRetries:       2,
			RecentJournalEntries: 10,
			MinCandidates:        20,
			MaxCandidates:        30,
			MaxTokensPerReview:   200_000,
			TimeoutMinutes:       15,
		},
	}
}

func (c Config) MaxMissedReviewAge() time.Duration {
	return time.Duration(c.Recovery.MaxMissedReviewAgeMinutes) * time.Minute
}

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if err != nil {
		return Config{}, fmt.Errorf("read configuration: %w", err)
	}

	cfg := WithTechnicalDefaults()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse configuration %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid configuration %s: %w", path, err)
	}
	return cfg, nil
}

var clock = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func (c Config) Validate() error {
	var errs []error
	check := func(ok bool, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}

	if c.Timezone == "" {
		errs = append(errs, errors.New("timezone is required"))
	} else if _, err := time.LoadLocation(c.Timezone); err != nil {
		errs = append(errs, fmt.Errorf("timezone: %w", err))
	}
	check(c.BaseCurrency != "", "baseCurrency is required")

	check(c.Mandate.MonthlyDeposit >= 0, "mandate.monthlyDeposit cannot be negative")
	check(c.Mandate.BenchmarkISIN != "", "mandate.benchmarkISIN is required")
	check(c.Mandate.MaxCashPctBeforeJustification > 0, "mandate.maxCashPctBeforeJustification is required")

	check(c.Risk.MaxPortfolioRiskClass >= 1 && c.Risk.MaxPortfolioRiskClass <= 7,
		"risk.maxPortfolioRiskClass must be within 1..7")
	check(c.Risk.MaxPositionPct > 0, "risk.maxPositionPct is required")
	check(c.Risk.MaxHighRiskPositionPct > 0, "risk.maxHighRiskPositionPct is required")
	check(c.Risk.MaxHighRiskPositionPct <= c.Risk.MaxPositionPct,
		"risk.maxHighRiskPositionPct cannot exceed maxPositionPct")
	check(c.Risk.HighRiskFromClass >= 1 && c.Risk.HighRiskFromClass <= 7,
		"risk.highRiskFromClass must be within 1..7")
	check(c.Risk.MaxSectorPct > 0, "risk.maxSectorPct is required")

	check(c.TradeQuota.MaxPerDay > 0, "tradeQuota.maxPerDay is required")
	check(c.TradeQuota.MaxScheduled > 0 && c.TradeQuota.MaxScheduled < c.TradeQuota.MaxPerDay,
		"tradeQuota.maxScheduled must be between 1 and maxPerDay-1 to leave a reserve")

	check(c.Costs.Brokerage.Fixed >= 0 && c.Costs.Brokerage.Rate >= 0, "costs.brokerage is invalid")
	check(c.Costs.FXConversionRate >= 0, "costs.fxConversionRate cannot be negative")
	check(len(c.Withholding.ByCountry) > 0, "withholding.byCountry is required")
	for country, rate := range c.Withholding.ByCountry {
		check(rate >= 0 && rate <= 1, "withholding rate for %s must be within 0..1", country)
	}

	check(len(c.Schedule.Reviews) > 0, "schedule.reviews must not be empty")
	for _, review := range c.Schedule.Reviews {
		check(clock.MatchString(review), "schedule.reviews entry %q must be HH:MM", review)
	}
	check(clock.MatchString(c.Schedule.MorningReport), "schedule.morningReport must be HH:MM")
	check(clock.MatchString(c.Schedule.WatcherFrom), "schedule.watcherFrom must be HH:MM")
	check(clock.MatchString(c.Schedule.WatcherTo), "schedule.watcherTo must be HH:MM")
	check(c.Schedule.WatcherEveryMinutes > 0, "schedule.watcherEveryMinutes is required")

	check(c.Triggers.NewsSeverityLevel >= 1 && c.Triggers.NewsSeverityLevel <= 3,
		"triggers.newsSeverityLevel must be within 1..3")

	check(c.Agent.MinCandidates <= c.Agent.MaxCandidates, "agent candidate range is inverted")
	check(c.Agent.TimeoutMinutes >= 1, "agent.timeoutMinutes must be at least 1")

	check(c.Screen.LookbackDays >= 100, "screen.lookbackDays must be at least 100")
	check(c.Screen.MinBars >= 61, "screen.minBars must be at least 61 to estimate volatility")
	check(c.Screen.Workers >= 1, "screen.workers must be at least 1")
	check(c.Screen.MaxRiskClass >= 0 && c.Screen.MaxRiskClass <= 7, "screen.maxRiskClass must be within 0..7")
	check(c.Screen.MinDailyTradedValue >= 0, "screen.minDailyTradedValue cannot be negative")
	check(c.Screen.MaxSharePerCountryPct >= 0 && c.Screen.MaxSharePerCountryPct <= 100, "screen.maxSharePerCountryPct must be within 0..100")
	check(c.Screen.MaxSharePerSectorPct >= 0 && c.Screen.MaxSharePerSectorPct <= 100, "screen.maxSharePerSectorPct must be within 0..100")

	return errors.Join(errs...)
}
