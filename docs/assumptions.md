# Assumptions to verify

All of them are configurable in `internal/config`. None is a hidden constant.

| Topic | v1 assumption | What to confirm | Status |
|---|---|---|---|
| Markets | Continuous Market, Xetra, Euronext Paris, Amsterdam and Lisbon, Milan, London, NYSE and Nasdaq | The exact list at the broker | Pending |
| Reduced tariff | Not applied: 1.5 + 0.05% from 15 trades | Whether trades are counted per month or per quarter | Pending |
| Currency exchange | Cash is always EUR. Every trade or dividend in another currency pays 0.5% | Whether the broker converts automatically on every trade and dividend | Pending |
| ETFs with no purchase fee | Empty ISIN list | What remains valid in 2027 after the promotion that ends on 31/12/2026 | Pending |
| Source withholding | The table in `config.Withholding.ByCountry` | Rates by country | Pending |
| Spanish withholding | 19% on foreign dividends | The exact calculation base | Pending |
| Fractions | Not allowed | Whether the broker allows them | Pending |
| Settlement | Not modelled; sale proceeds are available at once | When sale proceeds become usable | Pending |
| Market data latency | Free or short-delay plan, recorded as a known bias | Measured delay before phase F3 | Pending |
| Remote report access | Read-only over a private network (Tailscale) | Whether to run it through nawdd | Open |
| Data provider | EODHD, provisional | The live test in `docs/data-providers.md` | Pending |
| Benchmark ETF | Not chosen | A global UCITS ACWI-type ETF, ISIN in the configuration | Pending |
