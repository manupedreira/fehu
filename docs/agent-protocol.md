# Agent protocol

The Go service starts the Python agent as a child process for each review and talks to it with **JSON lines** (one JSON object per line) over the agent's standard input and output. There is no network port, no token and nothing to open on Windows. The agent writes diagnostics to standard error, which the service logs.

The agent has no access to the ledger or to the database. It can only call the read-only tools the service offers and propose a response. The service validates the response, runs the orders through the rules engine and executes only what passes.

Every line in both directions is stored for audit (`Session.Audit`).

## Service to agent

| `type` | Fields | Meaning |
|---|---|---|
| `start` | `reviewId`, `kind` (`SCHEDULED` or `EXTRAORDINARY`), `trigger`, `snapshot`, `tools[]`, `limits` | Begins the review. `snapshot` holds the portfolio, the mandate summary, the candidates, the recent journal and the agenda. `tools` lists each tool with its name, description and input schema |
| `tool_result` | `id`, and `result` or `error` | Answer to a `tool_call` with the same `id` |
| `retry` | `reason`, `attempt`, and `problems[]` or `violations[]` | The proposal was refused. `SCHEMA`: it does not match the schema, and `problems` lists every failure. `RULES`: the rules engine refused some orders, and each violation carries `source` (for example `newOrders[0]`), `instrumentId`, `code` and `message` |
| `end` | `outcome` (`COMPLETED` or `FAILED`), `message` | The review is over. The agent must exit |

## Agent to service

| `type` | Fields | Meaning |
|---|---|---|
| `tool_call` | `id`, `name`, `args` | Calls a read-only tool |
| `usage` | `inputTokens`, `outputTokens` | Tokens spent since the last report. Past `limits.maxTokens` the review fails |
| `proposal` | `response` | The final answer, validated against [`schemas/review-response.schema.json`](schemas/review-response.schema.json) |
| `log` | `message` | Optional note for the audit trail |

## Limits and failure

- **Schema retries** (`Agent.MaxSchemaRetries`): a proposal that breaks the schema is sent back with all its problems. After the last retry the review fails.
- **Rule retries** (`Agent.MaxRuleRetries`): orders refused by the rules engine are sent back with their reasons. After the last retry the orders that passed go on and the rest are recorded as `ORDER_REJECTED`.
- **Token budget** (`Agent.MaxTokensPerReview`) and a cap on tool calls per review stop a runaway agent.
- If the process exits without a valid proposal, the review fails and a notification is sent.

## What the service checks beyond the schema

`positionReviews` covers every open position exactly once. `SELL` closes the whole position and `REDUCE` sells fewer shares than held. No instrument is traded twice in one response. A `LIMIT` order has a positive `limitPrice` and a `MARKET` order none. A purchase has a thesis, a horizon and an invalidation condition. `INVEST` needs at least one `BUY`, and `HOLD_CASH` needs a reason.

## Tools

All tools are read-only and return numbers computed by the service, so the agent never invents a price or a return. They are built per review in `internal/tools`.

| Tool | Returns |
|---|---|
| `get_portfolio` | Cash, positions with cost, price, weight and risk class, weights by country and sector, average risk class, pending orders and the remaining trade quota |
| `get_quote` | Latest price in its currency and in EUR, with the data delay |
| `get_history` | Daily closes plus volatility, risk class, returns and drawdown |
| `get_agenda` | Dividends of the last 12 months and upcoming earnings (earnings may be unavailable) |
| `get_news` | Recent news, or `available: false` when no news source is configured |
| `get_candidates` | The weekly screen's ranked candidates with their metrics |
| `check_orders` | Dry run of draft orders through the rules engine, with each violation. Nothing is placed |
| `get_journal` | Open theses with their invalidation conditions and the latest reviews |
| `get_market_status` | Whether each exchange is open and when it next opens |
| `get_fx` | EUR value of one unit of a currency (ECB) |

## Journal

`internal/journal` is the manager's memory, in its own append-only database apart from the ledger. After each review the service stores the review (outcome, market view, tokens), every position review, accepted and refused orders with their reasons, the cash decision and the theses opened and closed. A thesis opens when a purchase is accepted and closes when a full sale is accepted. A refused sale leaves it open. The full transcript of each conversation is stored too, for audit.

## Running a review

`internal/review` runs one review from start to end:

1. It fills the orders left pending by earlier reviews, so the agent sees the real portfolio.
2. It starts the agent (`Agent.Command`) and sends the snapshot: the mandate, the portfolio, the candidates, the journal and the state of the markets.
3. It serves the tools and validates the proposal as described above, within `Agent.TimeoutMinutes`.
4. Accepted orders become pending orders in the ledger and refused ones are recorded as rejected, both with their reasons. The review, its decisions and the full transcript go to the journal.
5. Orders that can execute now are filled. Every placed, filled, rejected or expired order produces a notification.

A failed review (no agent configured, a crash, a timeout, a bad proposal after the retries) is journaled and notified at high priority. The service keeps running.

## Simulated execution

`internal/executor` fills market orders at the current quote plus the configured slippage once the exchange is open, and charges the brokerage and FX costs. A limit order fills when the price touches its limit and expires at the end of its first session. An order that no longer fits at fill time, for example because the price rose beyond the available cash, is rejected with that reason. Quotes from the free sources are delayed, which makes fills slightly optimistic.

## Scheduler

`internal/scheduler` looks at the clock every 30 seconds and handles every slot of yesterday and today that is due and not yet recorded: the daily reviews and the weekly screen. A review that starts within 2 minutes of its slot runs. After a restart or a stall, a review up to `Recovery.MaxMissedReviewAgeMinutes` late runs only if one of the universe's exchanges is open. Otherwise the slot is recorded as missed and a high-priority notification is sent. Stale reviews are never replayed. Days on which none of the universe's exchanges opens are skipped. Every slot is recorded in the journal, so a restart never repeats one.
