# Examples

`fehu` has no built-in mandate. It will not start until you define your own budget, risk, universe and schedule.

- `config.example.json`: every setting `fehu` needs. Copy it to `config.json` and change it.
- `universe.example.json`: the instruments you allow and deny. Copy it to `universe.json`.
- `calendar.example.json`: optional corrections to the built-in market calendar (extra closures, forced openings, early closes). Copy it to `calendar.json`. Without it the rule-based calendar is used as is.

The values in these files are illustrations taken from the example mandate the project started from. They are not recommendations, they are not financial advice, and nothing in the code depends on them. Your own `config.json` and `universe.json` are ignored by git.

## The screen

The `Screen` section of `config.json` tunes the weekly screen: the highest risk class a candidate may have, the minimum average daily traded value in EUR, and how much of the candidate list one country or sector may take. Zero means no limit. `go run ./cmd/screencheck` runs it once over a small sample with real Yahoo data.

## Things you must replace

- `Mandate.BenchmarkISIN`: the instrument your results are compared against.
- All limits under `Risk` and `TradeQuota`: they express how much risk and activity you accept.
- `Costs` and `Withholding`: the fees of your broker and the withholding of your tax jurisdiction. The example uses ING's Orange Broker and Spain.
- `Schedule` and `Timezone`.

## Running

```bash
go run ./cmd/fehu -config config.json
```

A setup assistant that asks for all of this and writes the files for you is planned.
