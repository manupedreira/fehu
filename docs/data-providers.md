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

## 4. Pending live test

With a free EODHD key (20 calls a day), check:

1. `exchanges-list`: that Xetra, Euronext Paris, Amsterdam and Lisbon, Milan, London, Madrid, NYSE and Nasdaq exist.
2. A global ACWI-type UCITS ETF by ISIN, on Xetra and on London.
3. A quote, with its delay measured against a public source.
4. Dividends of a Spanish, a German and a US stock, with ex and payment dates.
5. Earnings calendar and news per instrument.
6. Which plan includes each of the above.

If anything fails, repeat with Twelve Data.

## 5. Decision

Pending the test. When finished, record the chosen provider and plan here.
