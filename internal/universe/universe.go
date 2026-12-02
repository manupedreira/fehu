package universe

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
)

type Type string

const (
	Stock Type = "STOCK"
	ETF   Type = "ETF"
	ETC   Type = "ETC"
	ETN   Type = "ETN"
)

type Instrument struct {
	ID        string
	ISIN      string
	Symbol    string
	Name      string
	Exchange  string
	Currency  string
	Country   string
	Sector    string
	Type      Type
	UCITS     bool
	RiskClass int
}

type Filter struct {
	Exchanges      []string
	Types          []Type
	AllowISINs     []string
	DenyISINs      []string
	AllowSectors   []string
	DenySectors    []string
	AllowCountries []string
	DenyCountries  []string
}

func DefaultFilter() Filter {
	return Filter{
		Exchanges: []string{"MC", "XETRA", "PA", "AS", "LS", "MI", "LSE", "NYSE", "NASDAQ"},
		Types:     []Type{Stock, ETF, ETC, ETN},
	}
}

func LoadFilter(path string) (Filter, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Filter{}, fmt.Errorf("read universe filter: %w", err)
	}
	var filter Filter
	if err := json.Unmarshal(data, &filter); err != nil {
		return Filter{}, fmt.Errorf("parse universe filter: %w", err)
	}
	return filter, nil
}

func (f Filter) Check(i Instrument) error {
	switch {
	case slices.Contains(f.DenyISINs, i.ISIN):
		return fmt.Errorf("%s is on the deny list", i.ISIN)
	case slices.Contains(f.DenySectors, i.Sector) && i.Sector != "":
		return fmt.Errorf("sector %q is on the deny list", i.Sector)
	case slices.Contains(f.DenyCountries, i.Country) && i.Country != "":
		return fmt.Errorf("country %q is on the deny list", i.Country)
	}

	if len(f.AllowISINs) > 0 && !slices.Contains(f.AllowISINs, i.ISIN) {
		return fmt.Errorf("%s is not on the allow list", i.ISIN)
	}
	if len(f.Types) > 0 && !slices.Contains(f.Types, i.Type) {
		return fmt.Errorf("instrument type %s is not allowed", i.Type)
	}
	if len(f.Exchanges) > 0 && !slices.Contains(f.Exchanges, i.Exchange) {
		return fmt.Errorf("exchange %s is not allowed", i.Exchange)
	}
	if len(f.AllowSectors) > 0 && !slices.Contains(f.AllowSectors, i.Sector) {
		return fmt.Errorf("sector %q is not allowed", i.Sector)
	}
	if len(f.AllowCountries) > 0 && !slices.Contains(f.AllowCountries, i.Country) {
		return fmt.Errorf("country %q is not allowed", i.Country)
	}
	if i.Type == ETF && !i.UCITS {
		return fmt.Errorf("%s is an ETF that is not UCITS and cannot be bought from Spain", i.ISIN)
	}
	return nil
}
