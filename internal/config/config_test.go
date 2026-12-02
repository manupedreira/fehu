package config

import (
	"sort"
	"testing"
)

func TestDefaultIsValid(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("default config should be valid: %v", err)
	}
}

func TestScheduledQuotaLeavesReserve(t *testing.T) {
	c := Default()
	c.TradeQuota.MaxScheduled = c.TradeQuota.MaxPerDay
	if err := c.Validate(); err == nil {
		t.Fatal("expected an error when scheduled quota uses the whole daily quota")
	}
}

func TestVolatilityBandsAreOrdered(t *testing.T) {
	c := Default()
	c.Risk.VolatilityBands[2].UpToPct = 0.1
	if err := c.Validate(); err == nil {
		t.Fatal("expected an error for non ascending volatility bands")
	}
}

func TestWithholdingCoversV1Markets(t *testing.T) {
	var countries []string
	for country := range Default().Withholding.ByCountry {
		countries = append(countries, country)
	}
	sort.Strings(countries)
	want := []string{"DE", "ES", "FR", "IT", "NL", "PT", "UK", "US"}
	if len(countries) != len(want) {
		t.Fatalf("got %v, want %v", countries, want)
	}
	for i := range want {
		if countries[i] != want[i] {
			t.Fatalf("got %v, want %v", countries, want)
		}
	}
}

func TestInvalidTimezoneIsRejected(t *testing.T) {
	c := Default()
	c.Timezone = "Mars/Olympus"
	if err := c.Validate(); err == nil {
		t.Fatal("expected an error for an unknown timezone")
	}
}
