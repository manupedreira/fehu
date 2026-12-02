package config_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manupedreira/fehu/internal/config"
	"github.com/manupedreira/fehu/internal/configtest"
)

func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStandardFixtureIsValid(t *testing.T) {
	if err := configtest.Standard().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestThereIsNoBuiltInMandate(t *testing.T) {
	err := config.WithTechnicalDefaults().Validate()
	if err == nil {
		t.Fatal("an empty configuration must be invalid: the user defines the mandate")
	}
	for _, field := range []string{"risk.maxPortfolioRiskClass", "tradeQuota.maxPerDay", "mandate.benchmarkISIN", "timezone"} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("error should ask for %s:\n%v", field, err)
		}
	}
}

func TestLoadRoundTripsAConfiguration(t *testing.T) {
	data, err := json.Marshal(configtest.Standard())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(write(t, string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Risk.MaxPortfolioRiskClass != 4 || cfg.TradeQuota.MaxPerDay != 5 {
		t.Fatalf("unexpected values after loading: %+v", cfg.Risk)
	}
}

func TestLoadAppliesTechnicalDefaultsOnly(t *testing.T) {
	standard := configtest.Standard()
	standard.Agent = config.Agent{}
	standard.Recovery = config.Recovery{}
	data, _ := json.Marshal(standard)

	var raw map[string]any
	_ = json.Unmarshal(data, &raw)
	delete(raw, "Agent")
	delete(raw, "Recovery")
	trimmed, _ := json.Marshal(raw)

	cfg, err := config.Load(write(t, string(trimmed)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Agent.MaxSchemaRetries != 2 || cfg.MaxMissedReviewAge().Hours() != 2 {
		t.Fatalf("technical defaults not applied: %+v %+v", cfg.Agent, cfg.Recovery)
	}
}

func TestLoadRejectsAMissingFile(t *testing.T) {
	_, err := config.Load(filepath.Join(t.TempDir(), "missing.json"))
	if !errors.Is(err, config.ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	data, _ := json.Marshal(configtest.Standard())
	tampered := strings.Replace(string(data), `{"Timezone"`, `{"Typo":1,"Timezone"`, 1)
	if _, err := config.Load(write(t, tampered)); err == nil {
		t.Fatal("an unknown field should be rejected so typos do not pass silently")
	}
}

func TestLoadRejectsAnEmptyObject(t *testing.T) {
	if _, err := config.Load(write(t, `{}`)); err == nil {
		t.Fatal("an empty configuration must be rejected")
	}
}

func TestScheduledQuotaLeavesReserve(t *testing.T) {
	c := configtest.Standard()
	c.TradeQuota.MaxScheduled = c.TradeQuota.MaxPerDay
	if err := c.Validate(); err == nil {
		t.Fatal("expected an error when scheduled quota uses the whole daily quota")
	}
}

func TestInvalidTimezoneIsRejected(t *testing.T) {
	c := configtest.Standard()
	c.Timezone = "Mars/Olympus"
	if err := c.Validate(); err == nil {
		t.Fatal("expected an error for an unknown timezone")
	}
}

func TestReviewTimesMustBeClockTimes(t *testing.T) {
	c := configtest.Standard()
	c.Schedule.Reviews = []string{"25:99"}
	if err := c.Validate(); err == nil {
		t.Fatal("expected an error for an invalid review time")
	}
}

func TestShippedExampleLoads(t *testing.T) {
	if _, err := config.Load("../../examples/config.example.json"); err != nil {
		t.Fatalf("the example configuration must stay valid: %v", err)
	}
}
