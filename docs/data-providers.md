# Data provider evaluation (F0)

Status: **preliminary**. Based on desk research on 2 Dec 2026. Prices and plan details come from indexed pages and third parties, and some contradict each other. The final decision needs the live test in section 4.

## 1. Criteria (section 8.1 of the specification)

Coverage of the v1 exchanges (UCITS ETFs included), low-latency quotes, daily history, dividends with ex and payment dates, earnings calendar, news per instrument, API limits and price.

## 2. Candidates

| Criterion | EODHD | Financial Modeling Prep | Twelve Data | Finnhub |
|---|---|---|---|---|
| v1 European exchanges | Xetra, Paris and Madrid confirmed. Amsterdam, London, Milan and Lisbon unconfirmed | Entry plans are US only. More coverage on higher plans | Built on Cboe Europe. Xetra, Euronext and BME unconfirmed | Europe probably paid plans only |
| UCITS ETFs | Xetra lists many UCITS ETFs in EUR. The rest unverified | Unverified | Unverified | Unverified |
| Latency | Live data delayed by 15 min or 1 min depending on tier. Which plan includes it is unconfirmed | Unverified | Unverified | US real time on the free plan |
| Dividends and calendar | Dividends on paid plans. Corporate calendar on higher plans | Unverified | Unverified | Unverified |
| News | Available, costing 5 calls per request | Unverified | Unverified | Company news on the free plan |
| Limits | Free: 20 calls a day. EOD and live cost 1 call | Free: 250 a day. Paid plans have per-minute and bandwidth limits | Basic: 8 credits a minute and 800 a day | Free: 60 calls a minute |
| Monthly price | 19.99 to 99.99 USD. The full plan is 99.99 USD, or 89.99 in some offers | 29 to 139 USD | Not verified precisely | Figures conflict between sources |

## 3. Provisional assessment

1. **EODHD** is the main candidate. It is the only one with European coverage confirmed in the sources, including Xetra with UCITS ETFs. The full plan includes dividends, calendar and news. It is also an official Deutsche Börse distributor.
2. **Twelve Data** is the alternative. Its European coverage seems centred on Cboe, which leaves doubts about Xetra, Euronext and BME.
3. **Financial Modeling Prep** and **Finnhub** are ruled out unless the test fails. Their cheap plans are aimed at the US.

The lowest EODHD tier covering live prices, dividends and calendar is probably the full plan (about 100 USD a month). This must be checked.

## 4. Live test of EODHD (free plan, 2 Dec 2026)

Run with `go run ./cmd/providercheck`. It reads the key from `.env` and never prints it. The free plan allows 20 calls a day.

| Check | Result |
|---|---|
| Exchange list | 70 exchanges. Madrid (`MC`), Xetra, Paris (`PA`), Amsterdam (`AS`), Lisbon (`LS`) and London (`LSE`) are present. The US is a single code, `US`, covering NYSE and Nasdaq |
| Milan | Not found. The exchange is absent from the list and `ENEL.MI` returns "Ticker Not Found". It may need a paid plan or may not be offered |
| Quotes | Work for Spain, Germany, the Netherlands, London and the US. They are **delayed by about 15 minutes** on the free plan |
| UCITS ETFs | A search by ISIN finds the listings of a global ACWI-type ETF on Xetra, London, Amsterdam and Swiss venues |
| Daily history | 255 bars for a Spanish stock over one year, enough for volatility (60 needed) |
| Dividends | Ex-date, payment date, amount and currency are returned, for Spanish and US stocks |
| Earnings calendar | **Blocked on the free plan**: "Only EOD data allowed for free users" |
| News | Not tested; it costs 5 calls per request |

## 5. Decision

EODHD is viable for the core of the system on the free plan, with these known limits:

- **Quote delay of about 15 minutes.** Simulated fills are slightly optimistic, and the watcher reacts to moves with that delay. This is recorded as a known bias.
- **No Milan.** The universe cannot include Milan with this provider unless a paid plan offers it.
- **No earnings calendar on the free plan.** The agent can run without it, since it only enriches the agenda. A paid plan or another source can add it later.
- **20 calls a day** is enough for tests, not for a running system. Quotes for the whole universe, history for the screen and news will need a paid plan.

The adapter is written against the `MarketDataProvider` interface, so a different provider can replace it. The next check is a paid-plan trial that covers real-time quotes, the earnings calendar, news and Milan.

## 6. Free-first combination (decided 2 Dec 2026)

No paid plan is bought until the first month shows the system works. Sources are combined behind `MarketDataProvider`:

| Source | Role | Caveats |
|---|---|---|
| Yahoo Finance (unofficial chart endpoint, no key) | Volume: quotes, daily history and ex-dates for the whole universe, including Milan | Unofficial: terms of service restrict use and the endpoint can change or block without notice. Quotes can be delayed. Fine for a paper-trading research project, not a commitment |
| EODHD free plan | Verification and gaps: ISIN search, instrument metadata, payment dates of dividends, cross-check of Yahoo prices | 20 calls a day, enforced by a local budget (`ErrBudgetExhausted`). Quotes delayed about 15 minutes. No earnings calendar and no Milan |
| ECB daily reference rates | FX rates to EUR | Daily fixing only, published around 16:00 CET |

`internal/data/router` tries the sources in order for each call and falls through on unsupported, not found, exhausted budget or network error. `CrossCheck` compares the first two quotes and flags a gap above a tolerance, so a bad Yahoo price is noticed. Earnings dates and news remain open until a free source or a paid plan covers them.

Known bias: delayed quotes make simulated fills slightly optimistic. It is recorded and revisited with real-time data.

### Live test of the combination (2 Dec 2026)

Run with `go run ./cmd/livecheck`.

| Check | Result |
|---|---|
| Yahoo quotes | Work for Madrid, Xetra, Amsterdam, London, Milan and the US. Europe is delayed 15 minutes, the US is live |
| Yahoo history and dividends | 256 daily bars and 4 dividends for SAN.MC |
| ECB rates | USD, GBP and CHF returned as EUR per unit |
| Yahoo vs EODHD | Gap of 0.02% (SAN.MC) and 0.06% (AAPL.US), so the cross-check tolerance can start at 1% |

Note: the London ETF `ISAC.LSE` is quoted in USD by Yahoo, so the currency must come from the data, never be assumed from the exchange.
