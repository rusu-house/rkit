"""Aggregate a curated, bounded comparison. Never read conversations or edit policy."""
import argparse
import hashlib
import json
import re
from datetime import datetime, timezone
from pathlib import Path
from statistics import median

# A local fix (inner) can pass before its effect is observed (outer).
# Keep missing observations unknown so a later comparison (memory) cannot
# mistake a lack of reports for a reduction in failures.
FLAGS = ("late_failure", "recurrence", "false_success", "missed_failure", "false_stop",
         "avoidable_intervention", "permission")


def instant(value):
    when = datetime.fromisoformat(value.replace("Z", "+00:00"))
    if when.tzinfo is None:
        raise ValueError("missing timezone")
    return when


def digest(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True).encode()).hexdigest()


def metrics(tasks):
    total = len(tasks)
    flags = {}
    for flag in FLAGS:
        count = sum(any(row.get(flag) is True for row in rows) for rows in tasks)
        missing = sum(any(row.get(flag) is None for row in rows) for rows in tasks)
        flags[flag] = dict(count=count, missing=missing,
                           rate=count / total if total and not missing else None)
    delays = [rows[0].get("notice_ms") for rows in tasks]
    return dict(n=total, **flags, notice_missing=delays.count(None),
                notice_p50_ms=median(delays) if delays and None not in delays else None)


def compare(plan, study, now):
    scope = {key: plan[key] for key in ("subject", "environment", "build")}
    if ("effect" not in plan["goals"] or not plan["environment"] or not plan["build"]
            or study["scope"] != scope or study["baseline"] == plan["build"]):
        raise ValueError("wrong subject, environment or build")
    for key in ("proposal", "scenario", "baseline"):
        if not re.fullmatch(r"[a-zA-Z0-9_.-]{1,100}", study[key]):
            raise ValueError("invalid identifier")
    minimum = study["minimum"]
    start, switch, end = map(instant, (study["start"], study["switch"], study["end"]))
    if not start < switch < end or type(minimum) is not int or minimum < 1:
        raise ValueError("invalid window or sample size")
    groups = {"before": {}, "after": {}}
    seen = {}
    for row in study["attempts"]:
        when = instant(row["at"])
        arm = "before" if when < switch else "after"
        version = study["baseline"] if arm == "before" else plan["build"]
        if (not start <= when < end or when > now or row["build"] != version
                or row["scenario"] != study["scenario"] or row["environment"] != plan["environment"]
                or row["policy"] != plan["subject"]["policy"]):
            raise ValueError("mixed comparison")
        for flag in FLAGS:
            if row.get(flag) is not None and type(row[flag]) is not bool:
                raise ValueError("invalid observation")
        if row.get("missed_failure") and not row.get("late_failure"):
            raise ValueError("missed failure without observed failure")
        delay = row.get("notice_ms")
        if delay is not None and (type(delay) is not int or delay < 0):
            raise ValueError("invalid notice delay")
        task = row["task"]
        if not isinstance(task, str) or not task or seen.setdefault(task, arm) != arm:
            raise ValueError("task is missing or spans two versions")
        groups[arm].setdefault(task, []).append(row)
    before, after = (metrics([sorted(rows, key=lambda r: instant(r["at"])) for rows in group.values()])
                     for group in groups.values())
    missing = any(m["notice_missing"] or any(m[k]["missing"] for k in FLAGS)
                  for m in (before, after))
    unsafe = any(after[k]["count"] for k in ("false_success", "missed_failure"))
    if now < end:
        reason, result = "observing", "pending"
    elif not before["n"] or not after["n"]:
        reason, result = "no-exposure", "unknown"
    elif missing:
        reason, result = "missing-data", "unknown"
    elif not after["late_failure"]["count"]:
        reason, result = "no-late-failure", "unknown"
    elif min(before["n"], after["n"]) < minimum:
        reason, result = "insufficient", "unknown"
    else:
        improved = (after["notice_p50_ms"] < before["notice_p50_ms"] and
                    all(after[k]["rate"] <= before[k]["rate"] for k in
                        ("recurrence", "false_stop", "avoidable_intervention")))
        reason, result = ("improved", "met") if improved else ("revisit", "fix")
    safety = "fix" if unsafe else ("met" if result in ("fix", "met") else result)
    summary = dict(proposal=study["proposal"], before=before, after=after,
                   reason=reason, comparison=result, safety=safety,
                   action="rollback-review" if unsafe else reason)
    # The cohort closes at end. Corrections can be verified later.
    at = now.astimezone(timezone.utc).isoformat()
    key = digest([study, at])
    observations = [dict(id=f"{name}-{key}", check=name, source="measurement",
                         verdict=summary[name], at=at) for name in ("comparison", "safety")]
    return summary, [dict(**scope, observations=observations)]


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("plan", type=Path)
    parser.add_argument("study", type=Path)
    parser.add_argument("--evidence", action="store_true")
    args = parser.parse_args()
    try:
        summary, batches = compare(json.loads(args.plan.read_text()), json.loads(args.study.read_text()),
                                   datetime.now(timezone.utc))
    except (KeyError, ValueError, TypeError, AttributeError, OSError):
        parser.error("invalid or incomplete comparison input")
    print(json.dumps(batches if args.evidence else summary))
