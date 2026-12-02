package universe

import (
	"os"
	"path/filepath"
	"testing"
)

func bank() Instrument {
	return Instrument{
		ID: "SAN.MC", ISIN: "ES0113900J37", Exchange: "MC", Type: Stock,
		Country: "ES", Sector: "Financials", Currency: "EUR",
	}
}

func TestDefaultFilterAllowsASpanishStock(t *testing.T) {
	if err := testFilter().Check(bank()); err != nil {
		t.Fatal(err)
	}
}

func TestExchangeOutsideTheUniverseIsRejected(t *testing.T) {
	i := bank()
	i.Exchange = "SW"
	if err := testFilter().Check(i); err == nil {
		t.Fatal("expected a Swiss listing to be rejected")
	}
}

func TestOnlyUCITSETFsAreAllowed(t *testing.T) {
	etf := Instrument{ID: "SPY.US", ISIN: "US78462F1030", Exchange: "NYSE", Type: ETF, UCITS: false}
	if err := testFilter().Check(etf); err == nil {
		t.Fatal("expected a US-domiciled ETF to be rejected")
	}
	etf.ISIN, etf.Exchange, etf.UCITS = "IE00B4L5Y983", "XETRA", true
	if err := testFilter().Check(etf); err != nil {
		t.Fatalf("UCITS ETF should be allowed: %v", err)
	}
}

func TestDenyListsWinOverEverythingElse(t *testing.T) {
	f := testFilter()
	f.AllowISINs = []string{"ES0113900J37"}
	f.DenySectors = []string{"Financials"}
	if err := f.Check(bank()); err == nil {
		t.Fatal("deny list should take precedence over the allow list")
	}
}

func TestAllowListRestrictsToItsEntries(t *testing.T) {
	f := testFilter()
	f.AllowISINs = []string{"ES0113900J37"}
	if err := f.Check(bank()); err != nil {
		t.Fatal(err)
	}
	other := bank()
	other.ISIN = "ES0000000000"
	if err := f.Check(other); err == nil {
		t.Fatal("an ISIN outside the allow list should be rejected")
	}
}

func TestFilterLoadsFromJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "universe.json")
	content := `{"Exchanges":["MC"],"Types":["STOCK"],"DenyCountries":["US"]}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := LoadFilter(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Check(bank()); err != nil {
		t.Fatal(err)
	}
	if len(f.DenyCountries) != 1 || f.DenyCountries[0] != "US" {
		t.Fatalf("deny countries = %v", f.DenyCountries)
	}
}

func testFilter() Filter {
	return Filter{
		Exchanges: []string{"MC", "XETRA", "PA", "AS", "LS", "MI", "LSE", "NYSE", "NASDAQ"},
		Types:     []Type{Stock, ETF, ETC, ETN},
	}
}

func TestShippedExampleLoads(t *testing.T) {
	f, err := LoadFilter("../../examples/universe.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Check(bank()); err != nil {
		t.Fatalf("the example universe should allow a Spanish stock: %v", err)
	}
}
