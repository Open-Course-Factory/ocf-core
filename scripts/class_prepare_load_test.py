#!/usr/bin/env python3
"""Time a whole-class lab preparation against a running ocf-core.

Prepares the runs of one lab for every learner of one class
(POST /teacher/groups/{group}/scenarios/{lab}/prepare), follows them until
none is waiting or being prepared, then prints how long each learner waited
for a slot, how long their run took to build, and the totals. The server's
LAB_PREPARE_CONCURRENCY decides how many runs build at once per server: set
it on the core under test, and run this once per value.

Usage (stdlib only):
  OCF_TOKEN=<a class manager's bearer token> \\
  scripts/class_prepare_load_test.py --api https://staging.example/api/v1 \\
      --group <class id> --lab <lab id> [--reset] [--poll 5]

--reset ends the class's runs of the lab first, and again at the end
(POST .../reset-sessions), so each measurement starts from nothing.

Size the class before you run it: every learner gets every machine of the
lab. A class of 30 on a 3-machine lab is 90 containers on the server.
"""

import argparse
import json
import os
import statistics
import sys
import time
import urllib.request
from datetime import datetime

OPEN = {"waiting", "preparing"}


def call(api, token, method, path):
    req = urllib.request.Request(api.rstrip("/") + path, method=method,
                                 headers={"Authorization": "Bearer " + token, "Accept": "application/json"})
    with urllib.request.urlopen(req, timeout=120) as resp:
        body = resp.read()
        return json.loads(body) if body else None


def when(stamp):
    # Go writes RFC 3339 with nanoseconds; Python keeps microseconds.
    if not stamp:
        return None
    head, sep, tail = stamp.partition(".")
    if sep:
        digits = "".join(c for c in tail if c.isdigit())
        tail = digits[:6] + tail[len(digits):]
        stamp = head + "." + tail
    return datetime.fromisoformat(stamp.replace("Z", "+00:00"))


def seconds(start, end):
    return (end - start).total_seconds() if start and end else None


def describe(values):
    values = [v for v in values if v is not None]
    if not values:
        return "n/a"
    values.sort()
    p90 = values[min(len(values) - 1, int(round(0.9 * (len(values) - 1))))]
    return f"min {values[0]:.1f}s  median {statistics.median(values):.1f}s  p90 {p90:.1f}s  max {values[-1]:.1f}s"


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--api", required=True, help="ocf-core base URL, ending in /api/v1")
    parser.add_argument("--group", required=True, help="the class's id")
    parser.add_argument("--lab", required=True, help="the lab's (scenario's) id")
    parser.add_argument("--poll", type=float, default=5, help="seconds between two reads of the progress")
    parser.add_argument("--reset", action="store_true", help="end the class's runs of the lab before and after")
    args = parser.parse_args()
    token = os.environ.get("OCF_TOKEN")
    if not token:
        sys.exit("OCF_TOKEN is not set")
    base = f"/teacher/groups/{args.group}/scenarios/{args.lab}"

    if args.reset:
        print("reset:", call(args.api, token, "POST", base + "/reset-sessions"))

    checks = call(args.api, token, "GET", base + "/launch-check")
    refused = [c for c in checks if not c.get("fits_now")]
    print(f"launch check: {len(checks)} learners, {len(refused)} would not start now")
    for c in refused:
        print(f"  {c['user_id']}: {c.get('now_reason') or c.get('reason')}")

    started = time.monotonic()
    call(args.api, token, "POST", base + "/prepare")
    while True:
        rows = call(args.api, token, "GET", base + "/prepare")
        counts = {}
        for row in rows:
            counts[row["status"]] = counts.get(row["status"], 0) + 1
        print(f"{time.monotonic() - started:7.1f}s  " + "  ".join(f"{k} {v}" for k, v in sorted(counts.items())), flush=True)
        if not OPEN & counts.keys():
            break
        time.sleep(args.poll)
    wall = time.monotonic() - started

    waits = [seconds(when(r["created_at"]), when(r.get("started_at"))) for r in rows]
    builds = [seconds(when(r.get("started_at")), when(r.get("finished_at"))) for r in rows if r["status"] == "ready"]
    totals = [seconds(when(r["created_at"]), when(r.get("finished_at"))) for r in rows if r["status"] == "ready"]
    print()
    print(f"learners {len(rows)}, ready {sum(r['status'] == 'ready' for r in rows)}, wall clock {wall:.1f}s")
    print("waiting for a slot: " + describe(waits))
    print("building a run:     " + describe(builds))
    print("asked to ready:     " + describe(totals))
    for r in rows:
        if r["status"] != "ready":
            print(f"  {r['user_id']}: {r['status']} {r.get('reason', '')} {r.get('message', '')}")

    if args.reset:
        print("reset:", call(args.api, token, "POST", base + "/reset-sessions"))


if __name__ == "__main__":
    main()
