# Assumptions

This file lists what the system assumes about the world and about its own behaviour. It does not list choices that belong to the user. Those are never assumed: the user defines them in the configuration file, and `fehu` refuses to start without them (see [Defined by the user](#defined-by-the-user)).

## Engine behaviour

| Topic | Assumption | Status |
|---|---|---|
| Concentration base | Position, sector and country weights are measured against the total portfolio value, cash included. The average risk class is measured against the invested amount only. An invested base would block the first purchase of an empty portfolio, and the idle-cash rule already limits cash | Decided |
| Country and sector limits | They apply to single stocks and sectors. ETFs and ETNs have no country or sector and are exempt | Open: how to treat the country exposure of a global ETF |
| Sales and the rules | A sale is only checked against shares held and the trade quota. It is never blocked by concentration or universe limits, so a position can always be reduced | Decided |
| Volatility history | At least 60 daily returns are needed. With fewer, the instrument gets no risk class and cannot be bought | Open: fall back to the KID SRI for new listings |
| Risk scale | The PRIIPs volatility bands are a fixed standard, not a preference | Decided |
| Fractions | Whole shares only | Verify with the broker |
| Stock splits | Only integer ratios that leave no fractional lot are applied; the rest are rejected | Verify how the broker settles fractions |
| Settlement | Not modelled: sale proceeds are available at once | Verify with the broker |
| Market data latency | Delayed quotes make simulated fills optimistic. The delay of the chosen provider is measured and recorded as a known bias | Measure before phase F3 |

## Broker mechanics

These values are data of a broker profile. The shipped example is ING's Orange Broker (Spain) and every value is editable. Confirm them with the broker you actually use.

| Topic | Assumption |
|---|---|
| Reduced tariff | Off by default. Whether the trade count is per month or per quarter is not confirmed |
| Foreign currency | Cash is held in the base currency and every trade or dividend in another currency pays the conversion rate once, on the principal |
| Brokerage fee in foreign currency | Computed in the trade currency and converted at the trade FX rate, with no extra spread |
| Brokerage cap | Applies only below a configured amount; behaviour above it is not confirmed |

## Tax mechanics

These values are data of a jurisdiction profile. The shipped example is Spain.

| Topic | Assumption |
|---|---|
| Source withholding | A rate per country, from the configuration |
| Home-country withholding | A flat rate on the gross amount of foreign dividends, in addition to the source withholding, and none on domestic dividends. How the double taxation deduction is credited is not modelled |
| Realised gains | FIFO lots, as in Spanish personal income tax |

## Defined by the user

None of these has a default in the code. They are asked for when the program is set up and live in `config.json`, which is not committed.

- The budget: initial capital, recurring deposits and their schedule.
- The risk appetite: maximum average risk class, limits per position, per sector and per country.
- The return target and the time horizon.
- The number of trades and alerts per day, and how many trades are reserved for extraordinary reviews.
- The universe: markets, instrument types, and the allow and deny lists by instrument, sector and country.
- The benchmark instrument.
- The broker profile and the tax jurisdiction.
- The schedule of reviews and the watcher.
- The LLM provider, the data provider and their keys.
- How reports are reached from outside the home network.
