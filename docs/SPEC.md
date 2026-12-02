# fehu — Specification v1.0

_Original: 30 Nov 2026. Translated to English and updated 2 Dec 2026. Source of truth for the project._

> **Stack change:** the service is written in Go and the manager agent in Python (Claude as the model). Where earlier drafts said TypeScript, Zod, pnpm or Vitest, read Go, schema validation, `go test` and, for the agent, `pydantic`. See the README.

> **The numbers in this specification are an example mandate.** The risk class of 4, the position, sector and country limits, the trade quota, the schedule and the universe describe the mandate the project started from. The program has no defaults for them: each user defines their own at setup. Fees and withholding rates are data of a broker and a jurisdiction profile.

## 0. Working conventions

1. Read this document completely before writing code.
2. Work in phases (section 12). At the end of each phase: run the tests, make a commit and summarise what was done and what remains.
3. Assumptions marked **[VERIFY]** are configurable. Never turn them into hidden constants.
4. Code, documentation, reports and notifications are written in English. The report language is a configuration option.
5. Clean Code: no unnecessary comments. When one is needed, it is in English.
6. Secrets live in `.env`, never in the repository. The system **never** has access to any real brokerage account.

## 1. Goal

Check, during a trial period, whether the decisions of an **autonomous** agent managing a paper portfolio deserve trust before they are used with real money. Only the paper portfolio exists in this phase.

- **Live trial:** a throwaway portfolio that is wiped before the official start.
- **Official start:** a configured date, with the first deposit on that day.

## 2. Components

| Component | Role | Uses an LLM? |
|---|---|---|
| Portfolio ledger | Cash, positions, lots, fees, FX, dividends. Single source of truth | No |
| Data | Quotes, history, FX rates, dividends, earnings calendar, news | No |
| Quantitative screen | Reduces the universe to a list of candidates for the manager | No |
| Rules engine | Risk, trade quota, concentration limits and costs | No |
| Manager | Decides what to buy and sell, with a thesis and a rationale | Yes (strong model) |
| Simulated executor | Turns valid orders into executed trades in the ledger | No |
| Watcher | Detects events between reviews, notifies trades, checks the system is alive | Yes (small model, only to classify news) |
| Reports | Daily summary and weekly and monthly evaluation | No (rationales come from the manager's journal) |

**Core principle:** the LLM proposes; the code validates and executes. The LLM never writes to the ledger, never provides a price and never computes a return.

## 3. Manager mandate

### 3.1 Capital and objective
- A recurring deposit (default 1,000 EUR) on the first business day of each month, modelled as a ledger event. The initial capital and the schedule are configurable.
- Objective: maximum return, with a **reference minimum of 9% a year after costs** (configurable).
- **Benchmark:** a global UCITS ACWI-type ETF that receives the same deposits and pays the same fees, bought and never sold. It is simulated in parallel in the same ledger, as a separate portfolio.

### 3.2 Universe: what the broker profile allows
The default profile is ING's Orange Broker (Spain).
- **Types:** stocks, ETFs, ETCs and ETNs (including crypto ETNs). No warrants, futures, options or CFDs.
- **v1 markets:** Spanish Continuous Market, main European exchanges (Xetra/Frankfurt, Euronext Paris/Amsterdam/Lisbon, Milan, London) and the US (NYSE, Nasdaq). **[VERIFY]** the exact list with the broker.
- **Out in v1:** markets the broker charges under a different tariff (Switzerland, Canada, Japan…).
- **ETFs:** UCITS only. US-domiciled ETFs cannot be bought from Spain.
- **Implementation:** a universe file (`universe/allowlist.*`) generated from the data provider with filters by exchange and type, and editable by hand. A deny list is supported.

### 3.3 Risk ("medium on average")
- Each instrument is classified from 1 to 7 by annualised volatility (1 year of daily returns), using the PRIIPs scale:

  | Class | Annualised volatility |
  |---|---|
  | 1 | < 0.5% |
  | 2 | 0.5–5% |
  | 3 | 5–12% |
  | 4 | 12–20% |
  | 5 | 20–30% |
  | 6 | 30–80% |
  | 7 | > 80% |

  For ETFs, if the provider gives the official SRI from the KID, that value is used.
- **Average portfolio risk ≤ 4**, weighted by the invested amount. Cash does not count, so that risk cannot be disguised by holding idle cash.
- Class 6–7 positions: at most **5%** of the portfolio each.
- Any position: at most **10%**.
- Sector: at most **30%**. Country: at most **ACWI weight + 15 points**. All configurable.
- Rules are checked **before** execution, on the portfolio as it would look after the order.

### 3.4 Trade quota
- At most **5 executed trades per calendar day** (Madrid time by default).
- Scheduled reviews may use at most **3** of them in total. The other **2** are reserved for extraordinary reviews launched by the watcher.
- Unused quota does not accumulate.
- An order placed while the market is closed is executed at the next open and counts toward the quota **of the day it executes**. The rules engine must also count orders that are pending execution.

### 3.5 Costs (ING tariffs) — all configurable
- **Brokerage fee:** 3 EUR/USD/GBP + 0.10% of the amount, capped at 20 on trades under 50,000.
- **Reduced tariff:** 1.5 + 0.05% from 15 trades. **[VERIFY]** whether they are counted per month or per quarter: sources disagree. Until confirmed, the base tariff applies.
- **Currency exchange:** 0.5% on each conversion. **[VERIFY]** whether the broker converts automatically on every trade and every dividend. v1 assumption: cash is always in EUR and every trade or dividend in another currency is converted at that 0.5%.
- **ETFs with no purchase fee:** a promotion runs until 31/12/2026. **[VERIFY]** what remains in 2027. Modelled as a list of ISINs with no purchase fee, which may be empty.
- **Simulated slippage:** 0.05% on market orders (configurable).

### 3.6 Dividends and withholding — configurable table **[VERIFY]**
| Country | Source withholding (assumption) |
|---|---|
| ES | 19% |
| US | 15% (with W-8BEN) |
| UK | 0% |
| DE | 26.375% |
| FR | 25% |
| NL | 15% |
| IT | 26% |
| PT | 25% |

- The Spanish 19% withholding also applies to foreign dividends. **[VERIFY]** the exact calculation base.
- The gross amount, source withholding, Spanish withholding and the net amount credited are recorded.
- Dividends are credited on the payment date to whoever held the share on the ex-dividend date.

## 4. Autonomy (critical requirement)

An earlier attempt failed because the agent only acted when asked. Mandatory rules:

1. **The clock triggers it, not the user:** scheduled reviews are launched by the scheduler and extraordinary ones by the watcher. No step requires human intervention.
2. **Every review follows a fixed script:** update prices, FX rates and news; review each position against its thesis and invalidation conditions; analyse the screen's candidates; decide.
3. **A structured response is mandatory** (validated against a schema; section 7.3):
   - For **every** position: hold, reduce or sell, with a rationale.
   - For cash: invest it or justify why not.
   - "Do nothing" is a valid answer, but it must be explicit and argued.
   - If the response does not match the schema, the request is repeated (at most 2 times). If it keeps failing, the review is marked failed and a notification is sent.
4. **No human approval:** orders that satisfy the rules execute on their own. If any breaks them, the reasons are returned to the manager within the same review (at most 2 more attempts).
5. **Against passivity, without forcing trades:**
   - The monthly deposit is invested within 5 business days unless expressly justified.
   - If cash exceeds 20%, the manager must justify it in every review.
   - If 10 business days pass without trading and the benchmark has moved more than 3%, the summary highlights it.
6. **Its own memory:** the manager's journal stores open theses, the decisions of each review and its market view. Each review receives the recent journal and starts from it.

## 5. Calendar (timezone Europe/Madrid by default)

| Time | What happens |
|---|---|
| ~8:00 | Daily summary of the previous day (business days only) |
| ~8:30 | Review 1: Asia close, overnight US news, before Europe opens |
| ~15:00 | Review 2: mid-session Europe, before Wall Street opens |
| ~22:30 | Review 3: after the US close. Orders wait for the next open |
| 9:00–22:00, every 5–10 min | The watcher polls prices and news |
| Sunday night | The screen recomputes volatilities, risk classes and candidates |

- Per-exchange holiday calendar: orders only execute with their market open.
- A day counts as a business day if at least one market in the universe opened.

## 6. Portfolio ledger

### 6.1 Design
- **SQLite** with an append-only events table. Events are never modified or deleted. The state (cash, positions, lots) is computed from the events. Everything can be rebuilt from scratch.
- **Decimal precision for money:** no floating point for money. Integer cents or a decimal library.
- There is one portfolio for the manager and another for the benchmark.

### 6.2 Events
- `DEPOSIT`
- `ORDER_CREATED`, `ORDER_REJECTED` (with reasons), `ORDER_FILLED`, `ORDER_EXPIRED`
- `FEE`: standalone fees only (custody, for example). Brokerage fees and FX conversion costs are recorded inside the `ORDER_FILLED` or `DIVIDEND` event that caused them, so each cash movement is atomic and a fill can never exist without its costs
- `DIVIDEND`: gross, source withholding, Spanish withholding, net
- `CORPORATE_ACTION`: stock splits and reverse splits
- `PORTFOLIO_RESET`: only to wipe the throwaway portfolio before launch

### 6.3 Lots and FIFO
- Each purchase creates a lot with its date, quantity, price, fees and exchange rate.
- Sales consume lots in FIFO order, as in Spanish personal income tax. The realised gain or loss in EUR is recorded, along with how much of it is due to currency.

### 6.4 Simulated execution
- **Market orders with the market open:** executed at the current quote plus slippage.
- **Market orders with the market closed:** executed at the next session's opening price.
- **Limit orders:** valid for the session only. Executed if the price touches the limit; otherwise they expire. Because the system runs in real time, limit orders are checked against every new quote, not only at reviews.
- Whole shares only. **[VERIFY]** whether the broker allows fractions; v1 assumption: no.
- A purchase is rejected if there is not enough cash to pay for it with all its costs.
- Each fill stores the quote it used, so it can be audited.
- **[VERIFY]** settlement: whether the proceeds of a sale are available immediately. Not modelled in v1.

### 6.5 Minimum tests
- Buy and sell in EUR and USD with fees and currency exchange.
- FIFO with 3 lots and a partial sale.
- A US dividend with both withholdings.
- A stock split.
- State rebuilt from events equals the stored state.
- Quota: an order placed at 22:30 counts toward the next day.

## 7. Manager

### 7.1 LLM provider
- A common interface for several providers. Claude (Anthropic) is the default for the manager; Mistral and others can be added. Ollama or a small API model is used for the watcher.
- The manager is a **tool-using agent loop**, not a single call. It consults read-only tools served by the Go service (quote, history, news, dividends and earnings, the screen, risk and concentration calculations, its own journal). Its only action is to propose orders.
- The agent has no access to the ledger. Every number it uses comes from a tool.
- Every request and response is stored in full, to allow auditing. A token budget per review is configurable.

### 7.2 What it receives in each review
- Mandate, rules and costs (a fixed summary).
- Portfolio state: cash, positions with purchase price, current price, weight, risk class and thesis.
- Remaining quota for the day and whether the review is scheduled or extraordinary (with the triggering event).
- Recent journal: open theses and the last N decisions.
- Recent news for each position and a market summary: main indices and EUR/USD.
- About 20–30 candidates from the screen, with their metrics.
- Agenda: upcoming dividends and earnings releases.

### 7.3 Response schema
```json
{
  "marketView": "string",
  "positionReviews": [{
    "instrumentId": "string",
    "action": "HOLD | REDUCE | SELL",
    "quantity": "number (optional)",
    "rationale": "string",
    "thesisStillValid": "boolean"
  }],
  "newOrders": [{
    "instrumentId": "string",
    "side": "BUY | SELL",
    "quantity": "number",
    "orderType": "MARKET | LIMIT",
    "limitPrice": "number (optional)",
    "thesis": "string",
    "horizon": "string",
    "confidence": "number 0..1",
    "invalidation": "string"
  }],
  "cashDecision": { "action": "INVEST | HOLD_CASH", "rationale": "string" }
}
```
- `positionReviews` must include **every** open position. The validator checks it.

### 7.4 Validation loop
1. The rules engine evaluates the orders together: risk, concentration, quota, cash and universe.
2. If there are violations, they are returned to the manager with their reasons (at most 2 more attempts).
3. Valid orders go to the executor. Those that stay invalid are recorded as `ORDER_REJECTED`.

## 8. Data

### 8.1 Provider
Evaluate 2–3 modestly priced providers (EODHD, Financial Modeling Prep, Twelve Data, Finnhub) against: real coverage of the exchanges in 3.2 (UCITS ETFs included), low-latency quotes, daily history, dividends with ex and payment dates, earnings calendar, news per instrument, API limits and price. See `docs/data-providers.md`.

### 8.2 Interfaces
- `MarketDataProvider`: `quote`, `history`, `instrumentInfo` (exchange, currency, type, country, sector, ISIN), `dividends`, `earningsCalendar`, `marketCalendar`.
- `NewsProvider`: `newsFor(instrumentIds, since)`, `marketNews(since)`.
- **Reference FX rates:** the official daily ECB rate (free). The provider's rate for intraday quotes.
- A local cache to avoid spending API quota.

## 9. Watcher

- **Periodic polling** while markets are open: prices of the positions and the benchmark, and news.
- **Extraordinary review triggers**, all configurable:
  - A position moves ≥ 5% in a day, or more than 3 standard deviations.
  - The benchmark moves ≥ 3% in a day.
  - A news item about a position is classified as severe (level 3 of 3) by the small model: CEO departure, profit warning, regulatory investigation, takeover bid, dividend cut.
  - Each event triggers only one review.
  - A review is launched only if reserve quota remains. If none remains, a notification is still sent.
- **Notifications (ntfy):**
  - Every executed or rejected order, with its reason. Normal priority.
  - Every extraordinary review. High priority.
  - Failed reviews and errors. High priority.
- **External liveness check:** every review and every summary sends a signal to an external monitoring service (for example healthchecks.io), which alerts if the signal does not arrive.

## 10. Daily summary

Sent on each business day around 8:00, covering the previous day. Generated by code from the ledger. Only the texts (rationales and theses) come from the manager's journal.

**Output:** a short ntfy notification (total value, daily return, number of trades); a complete, self-contained, mobile-friendly HTML page at `reports/YYYY-MM-DD.html`; the same content as JSON.

**Content:**
1. **Header:** total value in EUR, cash, daily and cumulative return; comparison with the benchmark; average portfolio risk and quota used the previous day (x/5).
2. **Positions** (one row per instrument): name, ticker, market and type; first purchase date (each lot expands with its date and price); quantity; average purchase price with fees, in original currency and EUR; current price; gain or loss in EUR and %, separating the currency effect; weight, risk class, net dividends received; thesis with its invalidation condition.
3. **Previous day's trades:** time, buy or sell, instrument, quantity, execution price and total cost; rationale and whether it happened in a scheduled or extraordinary review (with the event); for sales, the realised FIFO gain or loss; rejected orders with their reason.
4. **Decisions without a trade:** positions it chose to hold and why; the justification for cash if it exceeds 20%.
5. **Agenda and system status:** upcoming dividends and earnings; reviews that failed or did not run; the passivity warning, if it applies.

**Remote access** to the report from a phone: served read-only over a private network (Tailscale, for example through nawdd), or attached to the ntfy notification.

## 11. Infrastructure

- **Stack:** a Go service with SQLite; a Python agent process. Go 1.27 or later.
- **A long-running process** with an internal scheduler in the configured timezone, installed as a system service (systemd on Linux, launchd on macOS, a Windows service or Task Scheduler on Windows). It starts on boot and restarts if it crashes. First-run setup is a web page on localhost, so no terminal is needed.
- **Machine setup:** no sleep; automatic time sync; optionally, power on after an outage (BIOS).
- **Missed reviews:** on start-up, missed reviews are looked up. If recent (under 2 hours) and a relevant market is still open, it runs. Otherwise it is recorded as missed and a notification is sent. It is never replayed with stale data.
- **Models:** the manager through an API. The watcher with Ollama if there is a GPU; otherwise a small API model.
- **Configuration:** typed and validated (`internal/config`), with fees, withholding, limits, schedules and triggers. Secrets in `.env`.
- **Logs:** structured, to file, with rotation.
- **Backup:** a daily copy of the SQLite database.

## 12. Phases and acceptance criteria

| Phase | Dates | Deliverable | Acceptance criterion |
|---|---|---|---|
| F0 Preparation | 1–3 Dec | Repository, stack, configuration and data provider evaluation | Provider chosen with a written evaluation. The [VERIFY] list reviewed |
| F1 Ledger | until 9 Dec | Events, FIFO lots, fees, FX, dividends, rebuild | The section 6.5 tests pass |
| F2 Data and rules | until 16 Dec | Data adapters, universe, screen, risk classes, rules engine, quota | The screen produces real candidates from several regions. The engine correctly rejects each kind of violation |
| F3 Manager and scheduler | until 21 Dec | Manager with its validation loop, journal and scheduler | 3 reviews a day with no intervention for 2 days in a row, with explicit decisions in all |
| F4 Watcher and reports | until 28 Dec | Polling, triggers, ntfy, daily summary, liveness check, system service | Correct daily summary 3 days in a row. A simulated event triggers an extraordinary review. Powering the machine off sends the external alert |
| F5 Dry run and launch | 29 Dec – 3 Jan | Fixes, wiping the throwaway portfolio | On launch day the deposit is recorded and the first review runs by itself |

## 13. Evaluation

**Every week and at the end of the trial:**
- Manager return versus the benchmark, after costs. One month is noise: it cannot confirm or rule out the 9%.
- Worst drawdown, portfolio turnover and total costs paid.
- **Thesis quality:** for each closed or reviewed trade, did the forecast hold? Did the invalidation condition trigger and did the manager act?
- **Autonomy:** reviews completed versus scheduled, explicit decisions in every review, passivity detected.
- **Watcher:** extraordinary reviews that were justified, false alarms and events it missed.

## 14. Out of scope (v1)

- The user's real portfolio. Later, the watcher may read it from a local file and raise alerts about it, never execute anything.
- Any connection to a real brokerage account.
- Derivatives, leverage and short positions.
- Markets outside section 3.2.

> Disclaimer: this system is an experiment with a paper portfolio. It is not financial advice.
