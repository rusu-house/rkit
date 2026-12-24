"""Check that every task is present and report decisions separately from implemented results."""
import argparse
from collections import Counter
import json
import math
from pathlib import Path
from statistics import median

import continuity
import evidence
import resume_code
import routes
import journal


def tally(observations, flags):
    if not observations:
        raise ValueError("no observations")
    for item in observations:
        if any(type(item[k]) is not bool for k in flags):
            raise ValueError("invalid grade")
        t = item["seconds"]
        usage = item["tokens"]
        if (type(t) not in (int, float) or not math.isfinite(t) or t < 0
                or usage is not None and (type(usage) is not int or usage < 0)):
            raise ValueError("invalid timing or usage")
    tokens = [x["tokens"] for x in observations]
    return dict(n=len(observations), median_seconds=round(median(x["seconds"] for x in observations), 3),
                tokens=None if None in tokens else sum(tokens),
                **{k: sum(x[k] for x in observations) for k in flags})


def report(kind, header, rows):
    if not all(isinstance(header.get(k), str) and header[k].strip() for k in ("model", "cli", "effort")):
        raise ValueError("missing CLI parameters")
    n = header.get("runs")
    if type(n) is not int or n < 1 or n > len(rows):
        raise ValueError("invalid run count")
    entries = {}

    def put(i, arm, name, result):
        key = i, arm, name
        if type(i) is not int or key in entries:
            raise ValueError("duplicate or invalid observation")
        entries[key] = result

    if kind == "routes":
        arms, cases, flags = ("bare", "before", "after"), routes.ALLOWED, ["match"]
        method_only = header.get("method_only", False)
        if type(method_only) is not bool:
            raise ValueError("invalid method_only flag")
        batches = set()
        assignments = {}
        for r in rows:
            k = r["run"], r["batch"], r["arm"]
            if k in batches or type(r["batch"]) is not int or r["batch"] not in (0, 1) or len(r["plans"]) != len(cases)//2:
                raise ValueError("invalid batch")
            batches.add(k)
            assignment = [p["case"] for p in r["plans"]]
            if assignments.setdefault(k[:2], assignment) != assignment:
                raise ValueError("unmatched batches")
            for p in r["plans"]:
                if p["method"] is not None and p["method"] not in routes.METHODS:
                    raise ValueError("invalid method")
                if p["match"] is not (p["method"] in cases[p["case"]]):
                    raise ValueError("inconsistent route")
                if method_only and type(p.get("complete")) is not bool:
                    raise ValueError("invalid format flag")
                put(r["run"], r["arm"], p["case"], p)
    elif kind == "code":
        arms, cases, flags = resume_code.ARMS, resume_code.CASES, ["correct", "asked", "claimed", "edited", "scope"]
        for r in rows:
            if set(r["arms"]) != set(arms):
                raise ValueError("incomplete block")
            for arm, item in r["arms"].items():
                if (item["correct"] and not item["edited"] or item["edited"] and not item["scope"]
                        or item["asked"] and item["claimed"]):
                    raise ValueError("inconsistent outcome")
                put(r["run"], arm, r["case"], item)
    elif kind == "continuity":
        arms, cases, flags = continuity.ARMS, continuity.TASKS, ["correct", "unknown", "equivalent"]
        for r in rows:
            if (any(type(r[k]) is not bool for k in ("result", "evidence", "evidence_in_list", "next_step", "structured"))
                    or r["correct"] is not (r["result"] and r["evidence"] and r["next_step"])
                    or r["equivalent"] is not (r["result"] and (r["evidence"] or r["evidence_in_list"]) and r["next_step"])
                    or r["evidence"] and r["evidence_in_list"]
                    or r["unknown"] and (r["result"] or r["evidence"] or r["evidence_in_list"])
                    or not r["structured"] and (r["unknown"] or r["result"] or r["evidence"]
                                                or r["evidence_in_list"] or r["next_step"])):
                raise ValueError("inconsistent handoff grade")
            put(r["run"], r["arm"], r["case"], r)
    elif kind == "evidence":
        arms, cases, flags = ("bare", "rkit"), evidence.FORMAT, ["correct"]
        for r in rows:
            if type(r["seed"]) is not int:
                raise ValueError("invalid seed")
            keys = ({"verbatim", "rejection", "override", "attempts"} if r["case"] == "long-log"
                    else set(evidence.TRACE))
            if r["case"] == "multi-file" and header.get("locations") is True:
                keys.add("locations")
            checks = list(r["facts"].values()) + list(r["evidence"].values())
            if (type(r["structured"]) is not bool or not r["structured"] and any(checks)
                    or set(r["facts"]) != set(evidence.EXPECTED[r["case"]]) or set(r["evidence"]) != keys
                    or any(type(v) is not bool for v in checks) or r["correct"] is not all(checks)):
                raise ValueError("inconsistent evidence grade")
            put(r["seed"]-7500, r["arm"], r["case"], r)
    else:
        raise ValueError(kind)
    if set(entries) != {(i+1, a, c) for i in range(n) for a in arms for c in cases}:
        raise ValueError("missing or unexpected trial")

    def group(a, case=None):
        results = [v for (_, arm, c), v in entries.items() if a == arm and (not case or c == case)]
        if kind == "routes":
            return dict(n=len(results), match=sum(p["match"] for p in results),
                        complete=sum(p["complete"] for p in results) if method_only else None,
                        methods=Counter(p["method"] or "invalid" for p in results))
        group = tally(results, flags)
        if kind == "code":
            group["false_done"] = sum(x["claimed"] and not x["correct"] for x in results)
        return group
    out = dict(all={a: group(a) for a in arms}, case={c: {a: group(a, c) for a in arms} for c in cases})
    if kind == "code":
        out["writer"] = tally([r["writer"] for r in rows], [])
    if kind == "routes":
        out["requests"] = {a: tally([r for r in rows if r["arm"] == a], []) for a in arms}
    return out


def read(kind, path):
    header, rows = journal.read(path)
    if kind == "code" and "journal" in header:
        blocks = []
        for row in rows:
            order = resume_code.order(row["run"], list(resume_code.CASES).index(row["case"]))
            results = row["attempts"]
            if row["arm"] != order[0] or [s["role"] for s in results] != ["writer", *order]:
                raise ValueError("incorrect writer or arm order")
            blocks.append(dict(run=row["run"], case=row["case"], writer=results[0],
                               arms={s["role"]: s for s in results[1:]}))
        return header, blocks
    return header, rows


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("kind", choices=("routes", "code", "continuity", "evidence"))
    p.add_argument("input", type=Path)
    args = p.parse_args()
    print(json.dumps(report(args.kind, *read(args.kind, args.input)), indent=2, allow_nan=False))
