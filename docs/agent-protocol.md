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

The service decides which tools exist. The planned set is quote, history, news, dividends and earnings, the screen, risk and concentration calculations, a dry-run of the rules for a draft order, and the manager's own journal. All are read-only and return numbers computed by the service, so the agent never invents a price or a return.
