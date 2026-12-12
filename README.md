# Market alert engine

A real-time alert engine in Go for hundreds of traders. They describe an event, the engine watches the market, and it records **one alert each time the event happens**, including across restarts.

| | |
|---|---|
| Live service (dashboard) | https://alertengine-96611.eastus2.cloudapp.azure.com |
| **Live backend API** (base URL, no authentication) | `https://alertengine-96611.eastus2.cloudapp.azure.com` ([endpoints](#part-3--using-the-api)) |
| Demo video (2 min) | https://youtu.be/rkqVhQMwM5k |
| Product overview | [`/about.html`](https://alertengine-96611.eastus2.cloudapp.azure.com/about.html) |
| Machine-readable API | [`/openapi.json`](https://alertengine-96611.eastus2.cloudapp.azure.com/openapi.json) |
| Guide for reviewers | [REVIEWING.md](REVIEWING.md) |

## Built to scale, not only for the hackathon

This is written as the start of a real service rather than a demo script. It follows standard engineering practice, and the scaling work was measured, not assumed ([Part 8](#part-8--what-we-did-to-make-it-scale)).

- **Layered by domain:** `controller`, `service`, `repository` and `worker`, with dependencies behind small interfaces.
- **Safe under concurrency:** one lock per symbol in a fixed order, and tests run with the race detector.
- **Durable and atomic:** alerts and rule state are written in one transaction.
- **Bounded:** limits on request size, rule size, candle history, result size, API credits and assistant requests.
- **Automated quality gates:** formatting, vet, race tests and lint on every push.
- **Operable:** structured logs, configuration from the environment, graceful shutdown, automatic restart, HTTPS, container and deploy scripts.

It runs on one server today. [Part 13](#part-13--known-limits-and-next-steps) says what comes next to grow beyond it.

## Tech stack

| Layer | Choice | Why |
|---|---|---|
| Language | Go 1.27 | Cheap concurrency, one static binary |
| HTTP API | Gin, with an explicit middleware chain | Recovery, logging and body limits in one place |
| Command line | Cobra | Run modes stay out of `main.go` |
| Logging | `log/slog` | Structured logs from the standard library |
| Storage | SQLite in WAL mode (`modernc.org/sqlite`, pure Go) | Transactions without a separate server |
| Market data | Twelve Data WebSocket (`coder/websocket`) and REST | Live ticks, daily candles, fundamentals, news |
| Request merging | `golang.org/x/sync/singleflight` | Identical calls cost one credit |
| Assistant | Azure OpenAI with tool calling | Plain English to validated rules |
| Interface | HTML, plain JavaScript, Tailwind CSS, embedded in the binary | Nothing separate to deploy |
| API description | OpenAPI (`/openapi.json`) | Readable by people and AI agents |
| Hosting | Azure VM, systemd, Caddy | Automatic restart and HTTPS |
| CI | GitHub Actions, golangci-lint | Every push is checked |

## The four questions, answered briefly

| Question | Short answer | Detail |
|---|---|---|
| How do I run it? | `cp .env.example .env`, add the Twelve Data key, `go run . serve` | [Part 1](#part-1--running-it) |
| Which levels are complete? | 1 to 9, with the limits of 7 and 8 stated | [Part 2](#part-2--levels-completed) |
| How are rules found for a tick? | Each symbol keeps its own rule list; a tick reads only that list | [Part 5](#part-5--how-rules-are-found-for-a-tick) |
| How are duplicate alerts prevented? | Fire on the change to true; alert and state saved in one transaction with a unique key | [Part 6](#part-6--how-duplicate-alerts-are-prevented) |
| How are credits spent? | Cache, merge identical requests, compute indicators locally, limit per minute | [Part 7](#part-7--how-credits-are-spent) |

## Contents

1. [Running it](#part-1--running-it)
2. [Levels completed](#part-2--levels-completed)
3. [Using the API](#part-3--using-the-api)
4. [Architecture](#part-4--architecture)
5. [How rules are found for a tick](#part-5--how-rules-are-found-for-a-tick)
6. [How duplicate alerts are prevented](#part-6--how-duplicate-alerts-are-prevented)
7. [How credits are spent](#part-7--how-credits-are-spent)
8. [What we did to make it scale](#part-8--what-we-did-to-make-it-scale)
9. [Reliability and recovery](#part-9--reliability-and-recovery)
10. [Interface and assistant](#part-10--interface-and-assistant)
11. [Code quality, testing and extending](#part-11--code-quality-testing-and-extending)
12. [Deployment](#part-12--deployment)
13. [Known limits and next steps](#part-13--known-limits-and-next-steps)

---

## Part 1 · Running it

### Requirements

- Go 1.27 or newer (or Docker)
- A Twelve Data API key, for market data. Without one the engine still serves the API and evaluates eval ticks.

### Start

```bash
cp .env.example .env      # set TWELVEDATA_API_KEY
go run . serve            # listens on :8080
```

With Docker:

```bash
docker build -t alertengine .
docker run -p 8080:8080 --env-file .env -v alerts:/data alertengine
```

Then open http://localhost:8080.

### Settings

Values come from `.env` (or `--env-file`) and the environment; the environment wins.

| Setting | Default | Meaning |
|---|---|---|
| `ADDR` | `:8080` | Listen address |
| `DB_PATH` | `alerts.db` | SQLite database file |
| `TWELVEDATA_API_KEY` | empty | Market data key |
| `CREDITS_PER_MINUTE` | `610` | Credit budget for REST calls |
| `FEED_SYMBOL_LIMIT` | `500` | Most symbols streamed over the WebSocket |
| `FEED` | `on` | `off` runs without the WebSocket |
| `EVAL_TOKEN` | empty | Empty means `/eval/ticks` is public, as the task asks. If set, a bearer token is required |
| `AZURE_OPENAI_ENDPOINT`, `_DEPLOYMENT`, `_KEY` | empty | Turn on the chat assistant (all three) |

---

## Part 2 · Levels completed

| Level | State | How it was checked |
|---|---|---|
| 1 Daily data | Done | Public evals: validation 8/8, CRUD 5/5, daily 13/13 |
| 2 Stream | Done | Public evals: stream 9/9, WebSocket prices, public HTTPS URL |
| 3 Restart | Done | Public evals: restart 3/3, run right after `kill -9` |
| 4 Stream indicators | Done | sma, ema, rsi, roc, macd, bbands against the API on 1min BTC/USD and EUR/USD candles: largest difference 0.022% |
| 5 Stream at scale | Done | Load tests with and without alerts firing, and over HTTP ([Part 8](#measured-results)) |
| 6 Fundamentals | Done | Public evals: fundamentals 3/3 |
| 7 Credit limit at scale | Built | Caching, merged requests, per-minute limiter, wait on 429. The limiter is unit tested; **not load tested against the real 610 budget** |
| 8 News and earnings | Built | Earnings through `field` (checked live). News rules are unit tested; **no new release has fired one live** |
| 9 UI | Done | One-screen dashboard with rule builder, fired and watching lists, and assistant |

---

## Part 3 · Using the API

**Live backend base URL:** `https://alertengine-96611.eastus2.cloudapp.azure.com`

Call any endpoint below against it directly, with no token. `{user_id}` is any name you choose; there is no login.

```bash
curl https://alertengine-96611.eastus2.cloudapp.azure.com/users/alice/rules
```

| Request | What it does |
|---|---|
| `POST /users/{user_id}/rules` | Create a rule: `201 {"rule_id"}`, or `400` with the reason |
| `GET /users/{user_id}/rules` | List rules |
| `DELETE /users/{user_id}/rules/{rule_id}` | Delete a rule; its past alerts are kept |
| `GET /users/{user_id}/alerts?since=` | Alerts detected at or after `since`, oldest first |
| `GET /users/{user_id}/rules/{rule_id}/backtest?days=30` | What would have fired over the last N trading days |
| `POST /eval/ticks` | Feed ticks for `EVAL:` symbols |
| `POST /users/{user_id}/chat` | Ask the assistant |

### Load testing the live backend

The same API is served at `https://alertengine-96611.eastus2.cloudapp.azure.com`, with no authentication.

- Use `EVAL:` symbols with `/eval/ticks`: they run the same pipeline as live prices and spend no API credits.
- A batch is all or nothing, and ticks of one symbol must be in time order, so give each parallel sender its own symbols.
- Request bodies are limited to 4 MB.
- The chat endpoint is capped at 20 requests a minute; leave it out of load tests.
- `python3 deploy/stress.py ./alertengine` starts a private copy on port 8099 and runs the HTTP load test in [Part 8](#measured-results).

### Create a rule

```bash
curl -X POST http://localhost:8080/users/alice/rules -d '{
  "name": "EUR/USD breakout with low RSI",
  "symbols": ["EUR/USD"],
  "condition": {"all": [
    {"left": {"price": {}}, "op": "crosses_above", "right": {"value": 1.085}},
    {"left": {"indicator": {"name": "rsi", "interval": "5min", "time_period": 14}}, "op": "lt", "right": {"value": 40}}
  ]}
}'
```

### Feed ticks and read the result

```bash
curl -X POST http://localhost:8080/eval/ticks -d '{"ticks": [
  {"symbol": "EVAL:A", "price": 1.0849, "timestamp": "2026-12-12T15:00:00.120Z"},
  {"symbol": "EVAL:A", "price": 1.0852, "timestamp": "2026-12-12T15:00:00.480Z"}
]}'
curl http://localhost:8080/users/alice/alerts
```

A batch is all or nothing: if any tick is invalid or out of order, the answer is `400` and nothing is applied. `200` is returned only after the alerts are saved.

### Rule schema

A condition is `{"all": [...]}`, `{"any": [...]}`, or a comparison `{"left", "op", "right"}`, nested to any depth up to 32 levels and 500 nodes.

| Operand | Meaning |
|---|---|
| `{"value": 1.085}` | Constant |
| `{"price": {}}` | Latest tick price; in daily rules, the latest daily close |
| `{"indicator": {"name", "interval", ...parameters}}` | `sma`, `ema`, `rsi`, `macd`, `bbands`, `roc` on `1min`, `5min`, `15min`, `30min`, `1h`, `1day`; other provider indicators on `1day` |
| `{"field": "earnings.earnings.0.surprise_prc"}` | Fundamentals: endpoint and path in its response |
| `{"news": {}}` or `{"news": {"contains": "dividend"}}` | The whole condition: alert on each new press release |

Operators: `gt`, `gte`, `lt`, `lte`, `crosses_above`, `crosses_below`.

Multi-line indicators take `output`: `macd`, `macd_signal`, `macd_hist` (default `macd`); `upper_band`, `middle_band`, `lower_band` (default `upper_band`). An unknown output is rejected with `400`.

**Mixing data kinds.** A rule that mixes intraday intervals with `1day` indicators or `field` is rejected with `400` and a reason, because the two are evaluated on different clocks. `price` can be combined with either.

---

## Part 4 · Architecture

One Go binary and one SQLite file. No queue or cache server.

```mermaid
flowchart LR
  WS[Twelve Data WebSocket] --> E
  EV[POST /eval/ticks] --> E
  E[Engine: one lock per symbol<br/>candles, indicators, rules] --> TX[(SQLite:<br/>alerts + state + candles)]
  D[Daily job, every minute] --> TX
  N[News job, every 5 minutes] --> TX
  R[Twelve Data REST<br/>cache + credit limiter] --> D
  R --> N
  R --> E
  API[REST API, dashboard, assistant] --> E
  TX --> API
```

### Code layout

`main.go` holds no logic; run modes are cobra commands. Each area lives in `app/<domain>`, split into `controller`, `service`, `repository` and `worker` where needed.

| Package | Responsibility |
|---|---|
| `app/rule` | Rule model, condition parser and evaluator, rule API |
| `app/engine` | Tick pipeline, candles, state, warm-up, flushing |
| `app/market` | Twelve Data client, limiter, cache, indicators, WebSocket feed |
| `app/daily` | Daily evaluation and backtest |
| `app/news` | Press release rules |
| `app/schedule` | Runs rules that are not driven by ticks |
| `app/alert` | Alert history API |
| `app/record` | What evaluators persist |
| `app/assistant` | Azure OpenAI client, tools, chat endpoint |
| `app/platform` | Settings, database, HTTP middleware |
| `app/web` | Dashboard, overview page, OpenAPI file, embedded in the binary |

### One evaluator

Live ticks, eval ticks, daily candles and backtests all call `condition.Step`. Eval ticks and the WebSocket share the same tick pipeline, so there is no separate path for testing.

### Evaluation semantics

- **Three values.** A comparison is true, false or *unknown* (data not there yet). Unknown never changes a rule's state.
- **Missing data.** A `field` path that does not exist for a symbol makes the comparison false.
- **Crossings** need a previous observation. With indicators, they are true only on the tick that closes the candle where the crossing happened.
- **Candles** close when the first tick of a later interval arrives. A candle exists only if a price fell in it, for `EVAL:` and real symbols alike.
- **Live time.** The feed stamps each price with the minute it belongs to, which decides its candle. `triggered_at` is the moment the event arrived. An event for an older minute corrects that candle's close and is not treated as a new price.
- **Daily rules** use closed candles only. A new rule looks at the latest closed candle. In backtest, a `field` has its current value on every day, as the task specifies.

---

## Part 5 · How rules are found for a tick

1. The engine holds a map from symbol to that symbol's state: last price, candle series and the list of rules watching it.
2. A tick locks its symbol, updates the candles, and checks only the rules in that list.
3. A rule over several symbols is listed under each of them and keeps separate state for each.

So the cost of a tick depends on the rules of **its own symbol**, not on the total number of rules.

- **Indicators are shared.** Each is computed once per (symbol, interval, parameters), however many rules use it, and updated incrementally when a candle closes.
- **Order and parallelism.** Ticks of one symbol are processed one at a time; different symbols run in parallel. A batch that spans symbols locks them in name order, so two batches cannot deadlock.
- **Daily and news rules** are not driven by ticks. They are run by a scheduler that evaluates each rule and symbol, at most 8 at once, and never the same one twice at once.

---

## Part 6 · How duplicate alerts are prevented

Four layers, each of which stands on its own:

1. **Edge triggering.** Every rule keeps one state per symbol and fires only when the condition *changes* to true. It fires again only after it has been false.
2. **One transaction.** The alert and that state are written together. A process killed at any moment has either both or neither.
3. **A unique key** on (rule, symbol, firing number) makes a second insert of the same firing do nothing. For news rules the number comes from the release ID, so one release alerts once.
4. **Unknown is not false.** After a restart, data that is still warming up cannot re-arm a rule.

If a commit fails, the symbol is dropped from memory and reloaded from disk, so memory never runs ahead of what is stored.

---

## Part 7 · How credits are spent

Every REST call costs one credit, and the budget is 610 per minute for the whole engine.

| Data | Calls | Kept for |
|---|---|---|
| Daily candles | One per symbol | 30 minutes, never past the UTC day |
| `sma`, `ema`, `rsi`, `macd`, `bbands`, `roc` | None: computed from the candles | |
| Other daily indicators | One per symbol and parameter set | 30 minutes |
| Fundamentals and earnings | One per symbol and endpoint | 6 hours |
| Press releases | One per symbol | 4 minutes (polled every 5) |
| Stream warm-up | One per symbol and interval | Stored in the database |
| Live prices | None: WebSocket | |

- **Sharing.** A thousand rules on one symbol cost the same as one. Identical requests made at the same moment are merged into one.
- **"No data" is remembered** for an hour, so a missing path is not asked for again and again.
- **The limiter** counts per calendar minute and makes callers wait. On a `429` the engine marks the minute as spent and waits for the next one instead of retrying.

By arithmetic, 610 credits a minute over a 30 minute cache allows about 18,000 daily symbols. That is a calculation, not a test result.

---

## Part 8 · What we did to make it scale

### The path of a tick

| Step | Why |
|---|---|
| Rules indexed by symbol | A tick never scans unrelated rules |
| Indicators shared and incremental | Cost does not grow with the number of rules using one |
| One lock per symbol | Symbols use all CPU cores without reordering ticks |
| 8 live lanes, a symbol always on the same one | Parallel processing of the feed, in order per symbol; a full lane slows the reader instead of using more memory |
| Writes only when something changes | A tick that fires nothing and changes no state costs no disk write; prices and open candles are saved once a second |

### Storage

| Step | Why |
|---|---|
| SQLite in WAL mode, `synchronous=NORMAL` | No disk sync per commit; data survives a killed process |
| One writer connection, 4 read-only ones | Writes never collide; listing alerts does not wait behind ticks |
| One transaction per batch | Fewer commits, and atomic alerts and state |
| The once-a-second save works 50 symbols at a time | Ticks never wait for the whole market to be written |
| Alert listing capped at the newest 10,000 | Bounded response size, and new alerts are always included |

### Memory and the API

| Step | Why |
|---|---|
| At most 1,000 candles per series | History cannot grow without end |
| Expired cache entries removed every 10 minutes | Unused symbols leave memory |
| Rules indexed by user | Listing one user's rules does not scan everyone's |
| 4 MB request body limit, server timeouts | One client cannot exhaust the server |

### The feed

- One WebSocket connection, subscriptions sent 100 symbols at a time, added and dropped as rules change.
- When there are more symbols than the limit, the most watched are streamed first, and the shortfall is logged.
- Symbols the provider refuses do not take a slot.
- Heartbeats every 10 seconds; 25 seconds of silence reconnects, with backoff from 1 to 10 seconds.
- After more than a minute away, the missed candles are fetched again, and indicators stay unknown until then.

### Problems we found by testing, and fixed

| Found | Fix | Effect |
|---|---|---|
| Restoring rules read all of a symbol's states once per rule | Read one state by primary key | 10,000 rules on one symbol: 43 s → 0.18 s |
| Every daily pass rebuilt every rule's indicators | Return early when no new candle has closed | No wasted work between candles |
| The periodic save locked every changed symbol at once | Chunks of 50 | Bounded waiting for ticks |
| Past 10,000 alerts the newest were not listed | Take the newest under the cap | New alerts always visible |
| Warm-up fetched fewer candles than the longest period allowed | Fetch 1,000 | Long periods can warm up |

### Measured results

All on the production server: 2 vCPU, 4 GB.

**Engine only** (`go test -v -run TestLoad ./app/engine/service`):

| Test | Result |
|---|---|
| 5,000 rules, 300 users, 500 symbols, no rule fires | about 100,000 ticks/s, p50 1.4 µs, p99 97 µs, slowest 38 ms, 6 MB heap |
| Every second tick of a symbol fires all its 10 rules | about 9,000 alerts/s written (1,800 ticks/s, p99 15 ms, slowest 67 ms) |

**Over HTTP** (`python3 deploy/stress.py ./alertengine`), 10,000 rules of 300 users on 500 symbols:

| Test | Result |
|---|---|
| Creating rules | about 2,000 requests/s, p99 40 ms |
| Batches of 100 ticks, nothing fires | p99 13 ms |
| Batches of 100 ticks that write about 2,000 alerts each | p99 125 ms |
| Listing rules / alerts | 2,600 / 1,700 requests/s, p99 20 / 31 ms |
| Memory, and restart after `kill -9` | 52 MB, 0.5 s |

These use simulated ticks. They do not cover thousands of live markets, or daily rules against the real credit budget.

---

## Part 9 · Reliability and recovery

**On start** the engine reads the stored rules, restores each rule's true or false state and the candles, and only then accepts requests. The feed resubscribes and indicators warm up from `/time_series`.

| Failure | What happens |
|---|---|
| Process killed | systemd restarts it at once; rules and states come from disk; no alert repeats |
| Restart while a request arrives | Caddy retries for up to 10 seconds |
| Feed drops | Reconnects with backoff; missed candles are refetched |
| Provider error or 429 | Evaluation is retried later; rule state is not changed |
| Failed database commit | The symbol is reloaded from disk |
| Power loss | The last few commits could be lost (a consequence of `synchronous=NORMAL`) |

`deploy/crashtest.sh` runs on the server and checks that `kill -9` neither loses rules nor repeats alerts.

---

## Part 10 · Interface and assistant

### Dashboard (`/`)

- Pick markets, then build conditions with nested AND and OR, indicator periods and lines, and latest against previous earnings.
- Presets for common setups, a sentence that reads the rule back, and a test on the last 30 days for price and daily rules.
- Live lists of what has fired and what is being watched.
- Each browser gets its own trader name; `?user=name` picks one.

### Assistant

`POST /users/{user_id}/chat` takes `{"messages": [{"role": "user", "content": "..."}]}` and returns `{"reply", "changed"}`.

A model on Azure OpenAI turns plain English into rules. It can only call a fixed set of tools (list, create, test and delete that user's rules, list alerts, read the latest close), with the same validation as the API.

- The model never decides when a rule fires; ordinary code does.
- A rule is deleted only if the user's latest message asks for it and names the rule, its ID, or "all". This is enforced in code.
- The server allows 20 messages a minute and 600 a day in total.

---

## Part 11 · Code quality, testing and extending

### Standards

`gofmt`, `go vet`, `go test -race` and `golangci-lint` run in GitHub Actions on every push, followed by the public evals that need no market data. Standard library first; `gin.New()` with an explicit middleware chain; `log/slog`; tests use `testing` only.

### Tests

| Area | What is tested |
|---|---|
| Operators | Each operator, including equality and a missing previous value |
| Indicators | sma, ema, rsi, roc, bbands against hand-worked values |
| Engine | One alert per change across restarts, batching, out-of-order batches, crossings on the closing tick, live correction of a candle |
| Daily | The public daily cases on recorded candles |
| Limiter, news, fields, authorization, alert listing, assistant | Their own unit tests |

### Extending

| To add | Change |
|---|---|
| An operator | One entry in `operators` |
| An operand or data source | A type and one entry in `operandParsers`, plus its value on the sources that supply it |
| A local indicator | A calculator, its case in `indicator.New`, an entry in `indicator.local`, and its parameters in `localSpec` |

---

## Part 12 · Deployment

An Azure VM running the binary under systemd (restart always), behind Caddy for automatic HTTPS.

```bash
sh deploy/deploy.sh <host>     # build for Linux, copy (with .env), install and restart
```

`deploy/setup.sh` is safe to run again. `deploy/teardown.ps1` deletes the Azure resource group and everything in it.

---

## Part 13 · Known limits and next steps

- **One server, one database file.** Next step: split symbols across instances and move to a server database.
- **No login.** Anyone who knows a user name can read and change its rules.
- **Alerts are recorded, not delivered.** There is no email or push notification yet.
- **500 streamed symbols** by default.
- **Unknown symbols are accepted** and never fire.
- **Levels 7 and 8** have the limits stated in [Part 2](#part-2--levels-completed).
