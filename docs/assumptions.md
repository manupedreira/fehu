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
| Brokerage fee in foreign currency | The fee is computed in the trade currency and converted at the trade FX rate, with no extra conversion spread. The 0.5% applies to the trade principal only | Whether the broker also charges the spread on the fee | Pending |
| Brokerage cap | 20 per trade, only below 50,000 | Behaviour at 50,000 and above | Pending |
| Spanish withholding on foreign dividends | 19% of the gross amount, in addition to the source withholding, and none on Spanish dividends | How the broker credits the double taxation deduction | Pending |
| Stock splits | Only integer ratios that leave no fractional lot; others are rejected | How the broker settles fractions (cash in lieu) | Pending |
| Concentration base | Position, sector and country weights are measured against the total portfolio value, cash included. The average risk class is measured against the invested amount only | Whether sector and country limits should use the invested amount instead. Decided on 2 Dec 2026 to keep the total as the base: an invested base would block the first purchase of an empty portfolio, and the 20% cash rule already limits idle cash | Decided |
| Country limit | Applies to single stocks only. ETFs and ETNs have no country or sector, so they are exempt from those two limits | How to treat the country exposure of a global ETF | Open |
| Sales and the rules | A sale is only checked against shares held and the trade quota. It is never blocked by concentration or universe limits, so a position can always be reduced | None | Decided |
| Volatility history | At least 60 daily returns are needed; fewer raises an error and the instrument gets no risk class | Whether to fall back to the KID SRI for new listings | Open |
| Fractions | Not allowed | Whether the broker allows them | Pending |
| Settlement | Not modelled; sale proceeds are available at once | When sale proceeds become usable | Pending |
| Market data latency | Free or short-delay plan, recorded as a known bias | Measured delay before phase F3 | Pending |
| Remote report access | Read-only over a private network (Tailscale) | Whether to run it through nawdd | Open |
| Data provider | EODHD, provisional | The live test in `docs/data-providers.md` | Pending |
| Benchmark ETF | Not chosen | A global UCITS ACWI-type ETF, ISIN in the configuration | Pending |
