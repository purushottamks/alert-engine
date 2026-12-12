# Alert engine

A real-time market alert engine in Go: users describe events, the engine watches the market and notifies each of them once per occurrence.

## Run

```bash
cp .env.example .env   # fill in the key and the eval token
go run . serve
```

## Deploy and delete

```bash
sh deploy/deploy.sh <host>          # build, copy, restart (also copies .env)
```

`deploy/teardown.ps1` deletes the Azure resource group and with it everything that was created. `deploy/crashtest.sh` runs on the server and checks that `kill -9` neither loses rules nor repeats alerts.

UI at `/`, API description at `/openapi.json`. Settings: `ADDR`, `DB_PATH`, `TWELVEDATA_API_KEY`, `EVAL_TOKEN`, `CREDITS_PER_MINUTE` (610), `FEED_SYMBOL_LIMIT` (500), `FEED=off` to run without the WebSocket. Production: systemd with automatic restart behind Caddy for HTTPS (`deploy/`), or the `Dockerfile`.

## Levels

Implemented, **not yet verified against live data**: daily rules and backtest, stream, restart, stream indicators, fundamentals. Not implemented: news alerts.

## One evaluator

Live ticks, eval ticks, daily candles and backtests all call `condition.Step`. `POST /eval/ticks` and the WebSocket feed share the same tick pipeline.

## How rules are found for a tick

Each symbol holds its own list of rules, so a tick touches only those. Indicators are computed once per (symbol, interval, parameters), incrementally on closed candles. Ticks of one symbol are serialized; different symbols run in parallel.

## How duplicate alerts are prevented

- A rule keeps one edge state per symbol and fires only on the change to true.
- Alerts and that state are written in one transaction; a unique key on (rule, symbol, firing number) backs it up.
- Missing data is *unknown*, not false, so a restart or warm-up never re-arms a rule.
- If a commit fails, the symbol is reloaded from disk.

SQLite runs in WAL mode with `synchronous=NORMAL`: committed data survives a killed process; a power loss could lose the latest commits.

## How credits are spent

- One `/time_series` call per symbol per 30 minutes for daily data; `sma`, `ema`, `rsi`, `macd`, `bbands` and `roc` are computed locally from it.
- Other daily indicators: one call per symbol and parameter set. Fundamentals: one per symbol and endpoint, cached 6 hours.
- Stream warm-up: one call per symbol and interval.
- A per-minute limiter covers every call. On 429 it waits for the next minute.
- Identical concurrent requests are merged.

## Extending

A new operand: a type plus one entry in `operandParsers`. A new operator: one entry in `operators`. A new local indicator: a calculator plus one entry in `indicator.local`.
