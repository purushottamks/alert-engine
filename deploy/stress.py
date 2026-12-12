"""Stress a throwaway engine on localhost: rules, ticks, reads and a kill -9 restart.

usage: python3 stress.py ./alertengine
It starts its own process on port 8099 with a temporary database and no API key.
"""
import json, os, shutil, signal, subprocess, sys, tempfile, time, urllib.request
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone

PORT, RULES, USERS, SYMBOLS = 8099, 10000, 300, 500
BASE = f"http://127.0.0.1:{PORT}"
work = tempfile.mkdtemp()
env = {**os.environ, "ADDR": f"127.0.0.1:{PORT}", "DB_PATH": f"{work}/a.db", "TWELVEDATA_API_KEY": "", "EVAL_TOKEN": ""}


def call(method, path, body=None):
    req = urllib.request.Request(BASE + path, method=method, data=json.dumps(body).encode() if body else None)
    start = time.perf_counter()
    with urllib.request.urlopen(req, timeout=60) as r:
        data = r.read()
    return time.perf_counter() - start, data


def boot():
    start = time.perf_counter()
    p = subprocess.Popen([os.path.abspath(sys.argv[1]), "serve", "--env-file", "/dev/null"], env=env, cwd=work,
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    while True:
        try:
            call("GET", "/users/x/rules")
            return p, time.perf_counter() - start
        except OSError:
            if p.poll() is not None:
                sys.exit("engine did not start")
            time.sleep(0.05)


def report(name, times, seconds, unit=""):
    times.sort()
    print(f"{name}: {len(times)/seconds:,.0f} req/s{unit}, p50 {times[len(times)//2]*1000:.1f} ms, p99 {times[int(len(times)*.99)]*1000:.1f} ms")


def run(name, fn, n, workers=20, unit=""):
    start = time.perf_counter()
    with ThreadPoolExecutor(workers) as pool:
        times = list(pool.map(fn, range(n)))
    report(name, times, time.perf_counter() - start, unit)


def rss(p):
    for line in open(f"/proc/{p.pid}/status"):
        if line.startswith("VmRSS"):
            return int(line.split()[1]) // 1024


symbol = lambda i: f"EVAL:S{i % SYMBOLS:03d}"
stamp = lambda s: (datetime(2026, 12, 12, 15, tzinfo=timezone.utc) + timedelta(seconds=s)).isoformat().replace("+00:00", "Z")
rule = lambda i: {"name": f"r{i}", "symbols": [symbol(i)], "condition": {"left": {"price": {}}, "op": "gt", "right": {"value": 100}}}

engine, _ = boot()
try:
    run("create rules", lambda i: call("POST", f"/users/u{i % USERS}/rules", rule(i))[0], RULES)
    for round_ in range(4):  # quiet, fire, quiet, fire
        price = 110 if round_ % 2 else 90
        run(f"eval ticks round {round_} ({'every rule fires' if round_ % 2 else 'nothing fires'}), 100 ticks per request",
            lambda b: call("POST", "/eval/ticks", {"ticks": [
                {"symbol": symbol(b * 100 + k), "price": price, "timestamp": stamp(round_)} for k in range(100)]})[0],
            SYMBOLS // 100, workers=5)
    run("list rules", lambda i: call("GET", f"/users/u{i % USERS}/rules")[0], 3000)
    run("list alerts", lambda i: call("GET", f"/users/u{i % USERS}/alerts")[0], 3000)
    print(f"memory {rss(engine)} MB, database {os.path.getsize(work + '/a.db') // 1024 // 1024} MB")
    engine.send_signal(signal.SIGKILL)
    engine.wait()
    engine, took = boot()
    print(f"restart after kill -9 with {RULES} rules: {took:.2f} s, memory {rss(engine)} MB")
finally:
    engine.kill()
    shutil.rmtree(work)
