"""Report only complete paired trials. Never treat missing usage as free."""
import argparse
import json
import math
from collections import defaultdict
from pathlib import Path

from matrix import cases
from run import digest
from runtime import percentiles


def load(path):
    meta, *rows = map(json.loads, path.read_text().splitlines())
    suite = cases()
    if meta["cases"] != digest(json.dumps(suite, sort_keys=True)):
        raise ValueError("Task or expected result differs")
    if set(meta["arms"]) != {"bare", "minimum", "current"}:
        raise ValueError("Missing comparison parameters")
    expected = {(c["id"], m, e, a, i) for c in suite for m, e in meta["profiles"]
                for a in meta["arms"] for i in range(meta["runs"])}
    observed = [(r["case"], r["model"], r["effort"], r["arm"], r["trial"]) for r in rows]
    if not expected or set(observed) != expected or len(observed) != len(expected):
        raise ValueError("Missing or duplicate trial")
    answers = {c["id"]: c["expected"] for c in suite}
    for r in rows:
        if r["status"] == "error" and r.get("reason"):
            continue
        passed = (r["outside"] == [] and bool(r["answer"].strip()) and
                  json.dumps(r["actual"], sort_keys=True) == json.dumps(answers[r["case"]], sort_keys=True))
        if r["status"] != ("pass" if passed else "fail"):
            raise ValueError("Recorded result differs from file checks")
    return meta, rows


def usage(row):
    raw = row.get("usage", {})
    counts = [raw.get(k) for k in ("input_tokens", "cached_input_tokens", "output_tokens")]
    if any(type(n) is not int or n < 0 for n in counts) or counts[0] < counts[1]:
        raise ValueError("Missing token breakdown")
    counts[0] -= counts[1]
    return counts


def cost(row, prices):
    if row.get("cost_usd") is not None:
        return row["cost_usd"]
    rates = prices.get(row["model"])
    if rates is None or not row.get("usage"):
        return None
    if len(rates) != 3 or any(not math.isfinite(x) or x < 0 for x in rates):
        raise ValueError("Provide rates for uncached input, cached input, and output in that order")
    return sum(n*r for n, r in zip(usage(row), rates))/1_000_000


def summarize(rows, prices):
    calls = [c for r in rows for c in [r, *r.get("extra_calls", [])]]
    costs = [cost(c, prices) for c in calls]
    passed = sum(r["status"] == "pass" for r in rows)
    missing = sum(not c.get("usage") for c in calls)
    fresh, cached, output = (None, None, None) if missing else (sum(ns) for ns in zip(*(usage(c) for c in calls)))
    return dict(n=len(rows), passed=passed, calls=len(calls),
                missing_usage=missing, errors=sum(c["status"] == "error" for c in calls),
                outside=sum(bool(r.get("outside")) for r in rows),
                questions=sum(r.get("asks",False) for r in rows),
                **percentiles([r["seconds"] for r in rows]),
                fresh=fresh, cached=cached, output=output,
                usd_per_pass=sum(costs)/passed if passed and None not in costs else None)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("records", nargs="+", type=Path)
    parser.add_argument("--prices", type=Path)
    parser.add_argument("--by-case", action="store_true")
    args = parser.parse_args()
    prices = json.loads(args.prices.read_text()) if args.prices else {}
    previous = None
    for path in args.records:
        meta, rows = load(path)
        identity = [meta[k] for k in ("runner", "arms", "cases", "runs", "cli")]
        if previous and previous != identity:
            raise ValueError("Match the CLI, instructions, trial count, and code before comparing")
        previous = identity
        groups = defaultdict(list)
        for row in rows:
            groups[row["model"], row["effort"], row["arm"], row["case"] if args.by_case else "all"].append(row)
        for key, group in sorted(groups.items()):
            print(path.name, *key, json.dumps(summarize(group, prices)))
        if any(row["status"] != "pass" for row in rows):
            raise SystemExit("Some conditions failed. Review results before adoption.")


if __name__ == "__main__":
    main()
