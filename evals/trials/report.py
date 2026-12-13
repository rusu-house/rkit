"""Summarize paired runs, or compare matched suites across Codex versions."""
import argparse
from collections import Counter
import json
import math
from pathlib import Path
from statistics import median

from trial import MODES, TASKS


def passed(row):
    return row["status"] == "accepted" and row["correct"]


def number(value):
    return type(value) in (int, float) and math.isfinite(value) and value >= 0


def read(path):
    rows = {}
    for line in path.read_text().splitlines():
        row = json.loads(line)
        key = row["mode"], row["case"]
        if key in rows or key[0] not in MODES or key[1] not in TASKS:
            raise ValueError("unexpected or duplicate trial")
        if row["status"] not in ("accepted", "rejected") or type(row["correct"]) is not bool:
            raise ValueError("incomplete trial")
        if type(row["claimed"]) is not bool or not number(row["seconds"]):
            raise ValueError("missing verdict or time")
        for field in ("usd", "tokens", "review_tokens", "review_seconds"):
            if row[field] is not None and not number(row[field]):
                raise ValueError("invalid measurement")
        if row["status"] == "accepted" and row.get("public_pass") is not True:
            raise ValueError("accepted without verification")
        if row["correct"] and row.get("public_pass") is not True:
            raise ValueError("contradictory outcome")
        reviewed = key[0] == "full" and row.get("public_pass") is True
        if not reviewed and any(row[k] is not None for k in
                                ("review_pass", "review_tokens", "review_seconds")):
            raise ValueError("unplanned review")
        if reviewed:
            if (row["review_pass"] is not (row["status"] == "accepted") or
                    not number(row["review_seconds"])):
                raise ValueError("invalid review")
        rows[key] = row
    if len({r["run"] for r in rows.values()}) != 1:
        raise ValueError("mixed run IDs")
    if len(rows) != len(MODES)*len(TASKS):
        raise ValueError("only complete paired trials can be compared")
    return rows


def complete_total(values):
    return None if None in values else sum(values)


def summarize(rows):
    successes = sum(map(passed, rows))
    usd = complete_total([r["usd"] for r in rows])
    reviewed = [r for r in rows if r["review_pass"] is not None]
    tokens = complete_total([r["tokens"] for r in rows])
    extra = complete_total([r["review_tokens"] for r in reviewed])
    return dict(n=len(rows), unattended_correct=successes,
                rate=successes/len(rows),
                bad_claims=sum(r["claimed"] and not r["correct"] for r in rows),
                false_accepts=sum(r["status"] == "accepted" and not r["correct"] for r in rows),
                median_seconds=median(r["seconds"] for r in rows),
                seconds_per_success=sum(r["seconds"] for r in rows)/successes if successes else None,
                implementation_tokens=tokens,
                review_tokens=extra, reviews=len(reviewed),
                review_seconds=sum(r["review_seconds"] for r in reviewed),
                review_caught=sum(not r["correct"] and not r["review_pass"] for r in reviewed),
                review_rejected_passing=sum(r["correct"] and not r["review_pass"] for r in reviewed),
                tokens_per_success=(tokens+extra)/successes
                if tokens is not None and extra is not None and successes else None,
                usd_per_success=usd/successes if usd is not None and successes else None)


def compare(runs, left, right):
    # Preserve the case/run pairing even when a different case was faster.
    pairs = [(run[left, task], run[right, task]) for run in runs for task in TASKS]
    wins = sum(passed(b) and not passed(a) for a, b in pairs)
    losses = sum(passed(a) and not passed(b) for a, b in pairs)
    unsafe = sum(b["status"] == "accepted" and not b["correct"] for _, b in pairs)
    slower = all(median(r[right, t]["seconds"] for r in runs) >
                 1.1*median(r[left, t]["seconds"] for r in runs) for t in TASKS)
    # Candidates require a separate targeted experiment. Never weaken guards.
    candidate = (len(runs) >= 5 and wins == 0 and slower and
                 all(passed(a) for a, _ in pairs))
    return dict(pair_count=len(pairs), gained=wins, lost=losses,
                correct_before_review_gained=sum(b["correct"] and not a["correct"] for a, b in pairs),
                correct_before_review_lost=sum(a["correct"] and not b["correct"] for a, b in pairs),
                false_accepts=unsafe, inspect_optional_overhead=candidate)


def report(paths):
    runs = [read(p) for p in paths]
    if len({next(iter(r.values()))["run"] for r in runs}) != len(paths):
        raise ValueError("duplicate run")
    identities = {tuple(row[k] for k in ("suite", "model", "codex", "effort", "rkit"))
                  for run in runs for row in run.values()}
    if len(identities) != 1:
        raise ValueError("mixed suite, runtime or model")
    suite, model, cli, effort, rkit = identities.pop()
    outcomes = {mode: summarize([r[mode, t] for r in runs for t in TASKS]) for mode in MODES}
    failures = {mode: dict(Counter(t for r in runs for t in TASKS if not passed(r[mode, t])))
                for mode in MODES}
    return dict(suite=suite, model=model, cli=cli, effort=effort, rkit=rkit,
                modes=outcomes, failures=failures,
                minimal_vs_bare=compare(runs, "bare", "minimal"),
                full_vs_minimal=compare(runs, "minimal", "full"))


def changes(old, new):
    if any(old[k] != new[k] for k in ("suite", "effort", "rkit", "cli")):
        raise ValueError("change only the model to measure an upgrade")
    if old["modes"]["bare"]["n"] != new["modes"]["bare"]["n"]:
        raise ValueError("different number of runs")
    if old["model"] == new["model"]:
        raise ValueError("expected a different model")
    return {mode: {"now_consistent": sorted(set(old["failures"][mode])-set(new["failures"][mode])),
                   "new_failures": sorted(set(new["failures"][mode])-set(old["failures"][mode])),
                   "rate_delta": new["modes"][mode]["rate"]-old["modes"][mode]["rate"]}
            for mode in MODES}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("runs", type=Path, nargs="+")
    parser.add_argument("--previous", type=Path, nargs="+")
    args = parser.parse_args()
    current = report(args.runs)
    if args.previous:
        current["upgrade"] = changes(report(args.previous), current)
    print(json.dumps(current, indent=2, sort_keys=True))
