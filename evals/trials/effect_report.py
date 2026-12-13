"""Compare autonomous repairs of the same historical failure across matched branches."""
import argparse
from collections import defaultdict
import json
import math
from pathlib import Path
from statistics import median

ARMS = ("initial", "control", "feedback", "retry", "review", "consult")
# Retry controls for a further editing attempt without a second opinion.
PAIRS = (("initial", "control"), ("initial", "feedback"), ("control", "feedback"),
         ("feedback", "retry"), ("feedback", "review"), ("feedback", "consult"),
         ("retry", "review"), ("retry", "consult"), ("review", "consult"))
COSTS = ("seconds", "tokens", "calls", "usd")


def validate(row):
    if not isinstance(row, dict) or not all(
            isinstance(row.get(k), str) and row[k].strip()
            for k in ("run", "case", "provider", "model", "suite", "arm")):
        raise ValueError("missing trial identity")
    if row["provider"] not in ("codex", "claude") or row["arm"] not in ARMS:
        raise ValueError("unknown provider or arm")
    if row.get("status") == "error" or any(type(row.get(k)) is not bool
                                           for k in ("claimed", "accepted", "hidden", "regression")):
        raise ValueError("incomplete trial")
    for k in COSTS:
        value = row[k]
        if value is None:
            continue
        types = (int,) if k in ("calls", "tokens") else (int, float)
        if type(value) not in types or not math.isfinite(value) or value < 0:
            raise ValueError("invalid " + k)


def passed(row):
    return row["accepted"] and row["hidden"] and row["regression"]


def total(rows, key):
    values = [r[key] for r in rows]
    return None if None in values else sum(values)


def summarize(rows):
    if not rows:
        return None
    n = len(rows)
    successes = sum(map(passed, rows))
    claims = sum(r["claimed"] for r in rows)
    bad = sum(r["claimed"] and not passed(r) for r in rows)
    costs = {k: total(rows, k) for k in COSTS}
    return dict(n=n, unattended_correct=successes, rate=successes/n,
                claims=claims, bad_claims=bad, bad_claim_rate=bad/claims if claims else None,
                false_accepts=sum(r["accepted"] and not passed(r) for r in rows),
                regressions=sum(not r["regression"] for r in rows),
                median_seconds=median(r["seconds"] for r in rows) if costs["seconds"] is not None else None,
                usd_per_success=costs["usd"]/successes if successes and costs["usd"] is not None else None,
                **costs)


def compare(groups, before, after):
    pairs = [(g[before], g[after]) for g in groups if before in g and after in g]
    if not pairs:
        return None
    gained = sum(not passed(a) and passed(b) for a, b in pairs)
    lost = sum(passed(a) and not passed(b) for a, b in pairs)
    left, right = zip(*pairs)
    delta = {}
    for key in COSTS:
        a, b = total(left, key), total(right, key)
        delta[key] = None if a is None or b is None else (b-a)/len(pairs)
    return dict(pair_count=len(pairs), gained=gained, lost=lost,
                rate_delta=(gained-lost)/len(pairs), mean_cost_delta=delta)


def report(paths):
    suite = None
    advisors = {}
    trials = defaultdict(lambda: defaultdict(dict))
    for path in paths:
        for line in path.read_text(encoding="utf-8").splitlines():
            row = json.loads(line)
            validate(row)
            if suite is not None and suite != row["suite"]:
                raise ValueError("mixed suites")
            suite = row["suite"]
            key = row["provider"], row["model"]
            if row["arm"] == "consult":
                advisor = row.get("advisor")
                if (not isinstance(advisor, str) or not advisor.strip() or
                        advisor.strip() == row["model"].strip() or advisors.setdefault(key, advisor) != advisor):
                    raise ValueError("expected one distinct advisor per model")
            group = trials[row["provider"], row["model"]][row["run"], row["case"]]
            if row["arm"] in group:
                raise ValueError("duplicate arm in paired trial")
            group[row["arm"]] = row
    if not trials:
        raise ValueError("no trials")
    providers = {"codex": None, "claude": None}
    for (provider, model), grouped in trials.items():
        groups = grouped.values()
        arms = {k: summarize([g[k] for g in groups if k in g]) for k in ARMS}
        comparisons = {b+"_vs_"+a: compare(groups, a, b) for a, b in PAIRS}
        if providers[provider] is None:
            providers[provider] = {}
        providers[provider][model] = dict(arms=arms, comparisons=comparisons, advisor=advisors.get((provider, model)))
    return dict(suite=suite, providers=providers)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("runs", type=Path, nargs="+")
    args = parser.parse_args()
    try:
        print(json.dumps(report(args.runs), indent=2, allow_nan=False))
    except (KeyError, ValueError, OSError, OverflowError) as error:
        parser.error(str(error))
