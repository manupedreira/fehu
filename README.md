<p align="center">
  <img src="assets/logo-rune.svg" alt="fehu" height="160">
</p>

# fehu

An autonomous broker that manages a simulated portfolio against real market data, under the costs and rules of a real brokerage account.

> **Disclaimer.** fehu is an experiment on a paper portfolio. It is not financial advice, and it never connects to a real brokerage account. Nothing here should be used to make investment decisions without your own judgement.

## Why

Most people who want to invest have neither the time nor the knowledge to analyse markets, follow positions and watch the news all day. fehu asks a narrow question: **can an LLM agent behave like a disciplined portfolio manager, and do its decisions deserve trust before real money is involved?**

It runs on its own, on a schedule, acts like a person who invests for a living, and keeps a written trail of every decision so the answer can be judged afterwards, against a benchmark, after costs.

## How it works

```
                 ┌────────────────────────────────────────────┐
                 │               Go service                   │
  market data ──▶│  scheduler · watcher · rules engine        │──▶ notifications
  news        ──▶│  paper broker · event ledger (SQLite)      │──▶ read-only web UI
                 └───────────────┬────────────────────────────┘
                                 │ read-only tools / order proposals (JSON)
                          ┌──────▼───────┐
                          │ Python agent │  LLM manager (Claude)
                          └──────────────┘
```

- **The LLM proposes; the code validates and executes.** The agent has no access to the ledger. It reads data through read-only tools and its only action is to propose orders. Every number it uses comes from a tool, never from the model.
- **An append-only event ledger.** Deposits, orders, fills, fees, FX conversions, dividends and corporate actions are events. The state (cash, positions, FIFO lots) is always rebuilt from them.
- **A rules engine that cannot be argued with.** Risk class, concentration, daily trade quota, cash and universe limits are checked before anything is executed, on the portfolio as it would look after the order.
- **Realistic paper trading.** Fills use real quotes, the market calendar, slippage and the broker's commissions, FX costs and dividend withholding.
- **Autonomy by design.** The clock triggers every review, not the user. Each review follows a fixed script and must give an explicit decision for every position and for the cash, even if that decision is "do nothing".
- **A watcher.** Between reviews it follows prices and news and can trigger an extraordinary review, with a reserved share of the daily trade quota.

## Configuration

`fehu` has no built-in mandate. Everything personal is defined by you, in `config.json` and `universe.json`, which are never committed. The program refuses to start without them. Secrets go in `.env`.

You define:

- the budget: initial capital, recurring deposits and their schedule
- the risk appetite, the return target and the time horizon
- the trade and alert limits per day
- the universe: markets, instrument types, allow list and deny list
- the broker profile (fees, currencies) and the tax jurisdiction
- the LLM provider and the data provider, with their keys

Start from [`examples/`](examples/README.md). Broker and tax-jurisdiction values are plain data, so supporting another broker or country means changing configuration, not code.

## Status

Early development. The foundations are in place; the product is not.

| Phase | Scope | Status |
|---|---|---|
| F0 | Repository, typed configuration, data provider evaluation | In progress |
| F1 | Event ledger, FIFO lots, fees, FX, dividends, rebuild from events | Done |
| F2 | Data adapters, universe, quantitative screen, risk classes, rules engine | In progress: rules engine, risk classes and universe done; data adapters (Yahoo, EODHD, ECB) and market calendar done; quantitative screen done; universe generation from a provider is next |
| F3 | Agent, validation loop, journal, scheduler | In progress: protocol, tools, journal, simulated executor, review runner and scheduler done and tested with a scripted agent. The Python agent with Claude is the only part missing |
| F4 | Watcher, daily report, notifications, system service | Planned |
| F5 | Dry run and launch | Planned |

## Development

Requires Go 1.27 or later.

```bash
go vet ./...
go test ./...
go run ./cmd/fehu
```

Secrets go in `.env`; see `.env.example`.

## Documentation

- [Specification](docs/SPEC.md)
- [Assumptions to verify](docs/assumptions.md)
- [Data provider evaluation](docs/data-providers.md)

## Out of scope

Real brokerage connections, derivatives, leverage and short positions.

## License

[GNU Affero General Public License v3.0](LICENSE).
