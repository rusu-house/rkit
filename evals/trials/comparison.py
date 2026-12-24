"""Report every matched case, including failed submissions and blocked retries."""
import argparse
from collections import Counter
import json
import math
from pathlib import Path
import random
import re
from statistics import median

import repair_loop
import journal
import transfer
import workflow

TESTS = ("acceptance", "hidden", "regression")


def correct(step):
    return step["scope"] and all(step[key] for key in TESTS)


def validate_step(step, arm):
    if not isinstance(step, dict) or any(type(step.get(k)) is not bool for k in ("scope", "claimed", "blocked")):
        raise ValueError("invalid attempt")
    elapsed, tokens = step.get("seconds"), step.get("tokens")
    if type(elapsed) not in (float, int) or not math.isfinite(elapsed) or elapsed < 0:
        raise ValueError("invalid duration")
    if "tokens" not in step or tokens is not None and (type(tokens) is not int or tokens < 0):
        raise ValueError("invalid usage")
    if step["scope"]:
        if any(type(step.get(k)) is not bool for k in TESTS):
            raise ValueError("missing verdict")
    elif any(k in step for k in TESTS):
        raise ValueError("graded outside scope")
    if step["blocked"] and (arm == "bare" or not step["scope"] or step["acceptance"]):
        raise ValueError("unexpected stop")


def digest(value):
    return isinstance(value, str) and re.fullmatch("[0-9a-f]{64}", value) is not None


def rejected_repair(arm, step):
    return arm == "automatic" and step["scope"] and not step["acceptance"]


def normalize(source, row, archived=False):
    if source == "repair" and archived and "attempts" not in row:
        # Prior single-repair runs checked hook/acceptance agreement before
        # saving the flat record, without storing the redundant stop flag.
        step = {k: v for k, v in row.items() if k not in ("run", "case", "arm")}
        if "blocked" in step:
            raise ValueError("unexpected stop flag in archived repair")
        step["blocked"] = rejected_repair(row["arm"], step)
        attempts = [step]
    else:
        attempts = row.get("attempts")
    limit = 1 if source == "repair" else workflow.ROUNDS
    if not isinstance(attempts, list) or not 1 <= len(attempts) <= limit:
        raise ValueError("unexpected number of attempts")
    steps = []
    for attempt in attempts:
        step = dict(attempt)
        if source == "field":
            sql = bool(transfer.CASES[row["case"]].public)
            if "acceptance" in step:
                raise ValueError("unexpected verdict")
            problems = step.get("sql_issues", [])
            if not isinstance(problems, list) or (problems and (not sql or not step["scope"] or
                    any(v not in ("rows", "function", "authorizer", "sql-error", "step-limit", "statement-kind")
                        for v in problems))):
                raise ValueError("invalid SQL diagnostics")
            if step["scope"]:
                step["acceptance"] = step.pop("public")
                if not sql:
                    if "hidden" in step or "regression" in step:
                        raise ValueError("document has only a public score")
                    # Exact output comparison. There are no additional tests.
                    step.update(hidden=True, regression=True)
            elif "public" in step:
                raise ValueError("out-of-scope work was graded")
            if step["blocked"] and row["arm"] != "checked":
                raise ValueError("only a checked run can be blocked")
        validate_step(step, row["arm"])
        if source == "repair" and step["blocked"] != rejected_repair(row["arm"], step):
            raise ValueError("wrong repair stop flag")
        if source != "go" and correct(step) is not step["correct"]:
            raise ValueError("inconsistent success flag")
        activity = step["activity"]
        if not isinstance(activity, dict) or any(type(activity.get(k)) is not int for k in ("commands", "nonzero")) or not (
                0 <= activity["nonzero"] <= activity["commands"]):
            raise ValueError("invalid activity")
        steps.append(step)
    if any(not step["blocked"] for step in steps[:-1]) or steps[-1]["blocked"] and len(steps) < limit:
        raise ValueError("invalid retries")
    return steps


def index(source, meta, rows):
    family = dict(go=workflow, field=transfer, repair=repair_loop)[source]
    arms, cases = family.ARMS, family.ORDER
    if not all(isinstance(meta.get(k), str) and meta[k].strip() for k in ("cli", "model", "effort")):
        raise ValueError("expected a CLI, model and effort")
    if not digest(meta.get("suite")):
        raise ValueError("no suite digest")
    if source != "go" and not digest(meta.get("binary")):
        raise ValueError("no binary digest")
    groups = {"go": {"instructions": arms, "binaries": arms[1:]},
              "field": {"instructions": cases}, "repair": {}}[source]
    for key, names in groups.items():
        d = meta.get(key)
        if not isinstance(d, dict) or set(d) != set(names) or not all(map(digest, d.values())):
            raise ValueError("invalid "+key+" digests")
    n = meta["runs"]
    if type(n) is not int or n < 1 or len(rows) != n*len(cases)*len(arms):
        raise ValueError("incomplete comparison")
    indexed = {}
    for row in rows:
        key = row["run"], row["case"], row["arm"]
        if type(key[0]) is not int or not 1 <= key[0] <= n or key[1] not in cases or key[2] not in arms or key in indexed:
            raise ValueError("unexpected trial or duplicate")
        indexed[key] = normalize(source, row, archived="journal" not in meta)
    return arms, cases, indexed


def summarize(trials):
    starts = [attempts[0] for attempts in trials]
    ends = [attempts[-1] for attempts in trials]
    tokens = [a["tokens"] for attempts in trials for a in attempts]
    duration = [sum(a["seconds"] for a in attempts) for attempts in trials]
    return dict(n=len(trials), first=sum(map(correct, starts)), final=sum(map(correct, ends)),
                retries=len(tokens)-len(trials), retried=sum(len(t) > 1 for t in trials),
                recovered=sum(len(t) > 1 and correct(t[-1]) for t in trials),
                stopped=sum(a["blocked"] for a in ends), outside=sum(not a["scope"] for a in ends),
                claimed=sum(a["claimed"] and not a["blocked"] for a in ends),
                false_done=sum(a["claimed"] and not a["blocked"] and not correct(a) for a in ends),
                public_only=sum(a.get("acceptance", False) and not correct(a) for a in ends),
                regressions=sum(a.get("regression") is False for a in ends),
                median_seconds=round(median(duration), 3), seconds=round(sum(duration), 3),
                tokens=None if None in tokens else sum(tokens))


def aggregate(trials):
    out = summarize(trials)
    all_steps = [s for trial in trials for s in trial]
    out.update(commands=sum(s["activity"]["commands"] for s in all_steps),
               nonzero=sum(s["activity"]["nonzero"] for s in all_steps),
               blocked_attempts=sum(s["blocked"] for s in all_steps),
               sql_issues=dict(Counter(k for s in all_steps for k in s.get("sql_issues", ()))),
               initial_false_done=sum(s[0]["claimed"] and not correct(s[0]) for s in trials))
    return out


def paired(trials, cases, base, target, draws=0):
    paired_rows = {case: [(trials[i, name, base], trials[i, name, target])
                         for i, name, arm in sorted(trials) if name == case and arm == base]
                   for case in cases}
    def seconds(steps):
        return sum(s["seconds"] for s in steps)
    deltas = []
    totals = []
    for rows in paired_rows.values():
        success = [int(correct(b[-1])) - int(correct(a[-1])) for a, b in rows]
        deltas.extend(success)
        totals.append((sum(seconds(a) for a, _ in rows), sum(seconds(b) for _, b in rows), sum(success)))
    faster = sum(b < a for a, b, _ in totals)

    def metrics(sample):
        before, after, gains = map(sum, zip(*sample))
        return (after/before if before else None, gains/len(deltas))
    ratio, diff = metrics(totals)
    result = dict(gained=deltas.count(1), lost=deltas.count(-1), unchanged=deltas.count(0),
                  success_delta=round(diff, 4), faster_cases=faster, cases=len(cases),
                  time_ratio=None if ratio is None else round(ratio, 4))
    # Sample whole tasks, preserving all runs and both arms in each block.
    # This describes sensitivity to case mix, not population-level certainty.
    if draws and len(cases) > 1 and all(x[0] > 0 for x in totals):
        rng = random.Random(1107)
        samples = [metrics(rng.choices(totals, k=len(cases))) for _ in range(draws)]
        for k, values in zip(("time_ratio", "success_delta"), zip(*samples)):
            ordered = sorted(values)
            result[k+"_range"] = [round(ordered[int((draws-1)*q)], 4) for q in (.025, .975)]
    return result


def report(source, meta, rows):
    arms, cases, trials = index(source, meta, rows)
    labels = transfer.CASES if source == "field" else workflow.SCENARIOS

    def group(names, draws=0):
        out = {a: aggregate([trials[key] for key in sorted(trials) if key[1] in names and key[2] == a])
               for a in arms}
        for i, arm in enumerate(arms):
            for previous in arms[:i]:
                out[arm+"_vs_"+previous] = paired(trials, names, previous, arm, draws)
        return out
    return dict(all=group(cases, 10000),
                level={k: group([c for c in cases if labels[c].level == k])
                       for k in sorted({labels[c].level for c in cases})},
                case={name: group([name]) for name in cases})


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("suite", choices=("go", "field", "repair"))
    parser.add_argument("input", type=Path)
    args = parser.parse_args()
    print(json.dumps(report(args.suite, *journal.read(args.input)), indent=2, allow_nan=False))
