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

UI at `/`, product overview at `/about.html`, API description at `/openapi.json`. Settings: `ADDR`, `DB_PATH`, `TWELVEDATA_API_KEY`, `EVAL_TOKEN`, `CREDITS_PER_MINUTE` (610), `FEED_SYMBOL_LIMIT` (500), `FEED=off` to run without the WebSocket. Production: systemd with automatic restart behind Caddy for HTTPS (`deploy/`), or the `Dockerfile`.

`/eval/ticks` is public: no token is needed, and it accepts `EVAL:` symbols only. Setting `EVAL_TOKEN` turns authorization on, after which a request without that bearer token gets 401.

## Levels

| Level | State | Evidence |
| --- | --- | --- |
| 1 Daily data | done | public evals: validation 8/8, CRUD 5/5, daily 13/13 |
| 2 Stream | done | public evals: stream 9/9 |
| 3 Restart | done | public evals: restart 3/3, run right after `kill -9` |
| 4 Stream indicators | done | sma, ema, rsi, roc, macd, bbands compared with the API on 1min BTC/USD and EUR/USD candles: largest difference 0.022% |
| 5 Stream at scale | done | load test below |
| 6 Fundamentals | done | public evals: fundamentals 3/3 |
| 7 Credit limit at scale | done | caching, merged requests and a per-minute limiter; not load tested against the real limit |
| 8 News and earnings | done | earnings through `field`; news rules `{"news": {}}` or `{"news": {"contains": "..."}}`, unit tested |
| 9 UI | done | `/` |

## Measurements

`go test -v -run TestLoad ./app/engine/service` on the production server (2 vCPU): 5,000 rules of 300 users on 500 symbols, about 100,000 ticks/s when no rule fires (p50 1.4 us, p99 97 us, max 38 ms, 6 MB heap). `TestLoadFiring`, where every second tick of a symbol fires all its 10 rules, writes about 9,000 alerts/s (1,800 ticks/s, p99 15 ms, max 67 ms).

The live feed stamps each price with the minute it belongs to, which decides its candle. `triggered_at` is the moment the event arrived, so `detected_at - triggered_at` is the engine's own delay. An event for an older minute corrects that candle's close and is not treated as a new price. After the feed has been away for more than a minute, candles are fetched again.

`EVAL:` symbols behave like real ones: a candle exists only if a tick fell in it, and until an indicator has enough candles no comparison with it fires.

## Mixing data kinds

A rule that mixes intraday intervals with `1day` indicators or `field` is rejected with `400` and a reason: the two are evaluated on different clocks. `price` can be combined with either.

`python3 deploy/stress.py ./alertengine` drives a separate copy over HTTP. On the same 2 vCPU server, with 10,000 rules of 300 users on 500 symbols:

- creating rules: about 2,000 requests/s, p99 40 ms;
- eval batches of 100 ticks: p99 13 ms when nothing fires, p99 125 ms when each tick fires 20 rules (about 2,000 alerts per request);
- listing rules 2,600 requests/s (p99 20 ms), listing alerts 1,700 requests/s (p99 31 ms);
- 52 MB memory, and 0.5 s to restart after `kill -9`.

## News alerts

A news rule alerts once for every press release published after the rule was created, for each of its symbols. Releases are polled every 5 minutes, and the release ID is part of the alert's unique key.

## Chat assistant

`POST /users/{user_id}/chat` takes `{"messages": [{"role": "user", "content": "..."}]}` and returns `{"reply", "changed"}`.
A model deployed on Azure OpenAI answers using tools that list, create, test and delete that user's rules, list alerts and read the latest close, so it goes through the same validation as the REST API.
It is off unless `AZURE_OPENAI_ENDPOINT`, `AZURE_OPENAI_DEPLOYMENT` and `AZURE_OPENAI_KEY` are set. The server allows 20 messages a minute and 600 a day in total.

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

A new operand: a type plus one entry in `operandParsers`. A new operator: one entry in `operators`. A new local indicator: a calculator and its case in `indicator.New`, an entry in `indicator.local`, and its parameters in `localSpec`.
