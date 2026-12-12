# Reviewing this entry

A map for checking the work quickly. Setup and design notes are in [README.md](README.md).

Live: https://alertengine-96611.eastus2.cloudapp.azure.com (API description at `/openapi.json`)

## Verify

Public evals, from the organizers' `evals/` folder:

```sh
python run_evals.py --url https://alertengine-96611.eastus2.cloudapp.azure.com --save-state state.json
# restart the service, then:
python run_evals.py --url https://alertengine-96611.eastus2.cloudapp.azure.com --after-restart state.json
```

Tests and load test:

```sh
go test -race ./...
go test -v -run TestLoad ./app/engine/service
```

## Where to look

| Task item | Code | Tests |
|---|---|---|
| Rule model and evaluator | `app/rule/condition` | through the engine and daily tests |
| Daily data and backtest (level 1) | `app/daily` | `app/daily/service/service_test.go` |
| Stream (level 2) | `app/engine`, `app/market/worker` | `app/engine/service/engine_test.go`, `app/engine/controller/controller_test.go` |
| Restart (level 3) | `app/rule/service` (`Restore`), `app/engine/service` | `TestFiresOncePerTransitionAcrossRestart`, `deploy/crashtest.sh` |
| Stream indicators (level 4) | `app/market/indicator`, `app/engine/service/series.go` | `TestIndicatorOnClosedCandlesSurvivesRestart` |
| Scale (level 5) | `app/engine/service` | `app/engine/service/load_test.go` |
| Fundamentals (level 6) | `app/market/service` | `app/market/service/service_test.go` |
| Credit limit (level 7) | `app/market/twelvedata/client.go`, `app/market/service` | none for the limiter |
| News and earnings (level 8) | `app/news`, `app/rule/condition/news.go` | `app/news/service/service_test.go` |
| Interface (level 9) | `app/web`, `app/assistant` | `app/assistant/service/service_test.go` |

The three README questions: [rules for a tick](README.md#how-rules-are-found-for-a-tick), [duplicate alerts](README.md#how-duplicate-alerts-are-prevented), [credits](README.md#how-credits-are-spent).

## Known limits

- `POST /eval/ticks` requires a token only when `EVAL_TOKEN` is set. The live server runs without one, so the endpoint is open.
- There is no user login.
- The credit limit is not load tested against the real limit.
- News alerts are unit tested but have not been seen on a live release.
- The load test times ticks in memory where no rule fires, so it does not measure alert writes.
- At most 500 symbols are streamed by default. Unknown symbols are accepted and never fire.
- Candles missed during a feed reconnect are not refilled.
- Indicator periods above 500 are accepted but cannot fully warm up.
