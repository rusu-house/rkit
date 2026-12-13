"""Summarize local learning records and compare like-for-like exposure cohorts.

The output contains only counts, rates, durations, costs and fixed labels. No model calls,
writes, task IDs, paths, issue identifiers or excerpts. See learning.md.
"""
import argparse
from collections import Counter
from datetime import datetime, timezone
import json
import math
from pathlib import Path
import re
from statistics import mean, median
import sys

SIGNALS = {"negation", "redo", "revert", "wrong-target", "missing-command",
           "build", "lint", "test", "typecheck"}
CATEGORIES = {"git", "testing", "build", "config", "tooling", "api-usage", "fs"}


def rows(path):
    with path.open(encoding="utf-8") as source:
        for line in source:
            if line.strip():
                record = json.loads(line)
                if not isinstance(record, dict):
                    raise ValueError("expected object")
                yield record


def history(root, name):
    for suffix in ("-archive", ""):
        path = root / f"{name}{suffix}.jsonl"
        if path.exists():
            yield from rows(path)


def histogram(records, allowed):
    return dict(Counter(r["category"] if r.get("category") in allowed else "other"
                        for r in records))


def instant(value):
    # Python 3.9 only accepts three or six fractional digits. Truncate
    # nanoseconds rather than rounding a task into the next time window.
    # Preserve minute-precision ISO 8601 windows accepted by earlier versions.
    value = re.sub(r"^([0-9]{4}-[0-9]{2}-[0-9]{2}[Tt ][0-9]{2}:[0-9]{2})(?=[Zz+-])",
                   r"\1:00", value)
    parts = re.fullmatch(r"([0-9]{4}-[0-9]{2}-[0-9]{2}[Tt ][0-9]{2}:[0-9]{2}:[0-9]{2})"
                         r"(?:\.([0-9]{1,9}))?([Zz]|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])", value)
    if not parts:
        raise ValueError("expected a timestamp with timezone")
    stamp, digits, offset = parts.groups()
    micros = (digits or "")[:6].ljust(6, "0")
    if offset in ("Z", "z"):
        offset = "+00:00"
    moment = datetime.fromisoformat(f"{stamp}.{micros}{offset}")
    return moment.astimezone(timezone.utc)


def task_id(record):
    key = record["task_id"]
    if not isinstance(key, str) or not key.strip():
        raise ValueError("task_id required")
    return key


def cohort(records, failed):
    known = sum(r["assessed"] for r in records)
    recurrence = len(failed)
    costs = [r["cost_usd"] for r in records if r.get("cost_usd") is not None]
    times = [r["elapsed_seconds"] for r in records if r.get("elapsed_seconds") is not None]
    total = len(records)
    timed = total > 0 and len(times) == total
    return {
        "exposed": total, "assessed": known,
        "recurrences": recurrence,
        "rate": recurrence / total if total and total == known else None,
        "timed": len(times),
        "mean_elapsed_seconds": mean(times) if timed else None,
        "median_elapsed_seconds": median(times) if timed else None,
        "priced": len(costs),
        "usd_per_exposure": math.fsum(costs) / total if total and len(costs) == total else None,
    }


def compare(ledger, exposures, issue, window, minimum):
    start, change, end = map(instant, window)
    if not start < change < end or minimum < 1 or not issue.strip():
        raise ValueError("invalid cohort settings")
    tasks = {}
    outside = set()
    for row in exposures:
        if row.get("issue") != issue:
            continue
        at = instant(row["ts"])
        key = task_id(row)
        if key in tasks or key in outside:
            raise ValueError("duplicate exposure")
        if not start <= at < end:
            outside.add(key)
            continue
        if type(row["assessed"]) is not bool:
            raise ValueError("ambiguous exposure")
        for metric in ("cost_usd", "elapsed_seconds"):
            value = row.get(metric)
            if value is not None and (type(value) not in (float, int) or not math.isfinite(value) or value < 0):
                raise ValueError("invalid measurement")
        tasks[key] = (at >= change, row)

    # Group by task, not by number of retries. The exposure timestamp assigns
    # the cohort even when the retrospective is written after deployment.
    failed = set()
    unmatched = set()
    for row in ledger:
        if issue not in (row.get("issue"), row.get("recurrence_of")):
            continue
        key = task_id(row)
        if key in tasks:
            if not tasks[key][1]["assessed"]:
                raise ValueError("an unassessed task has a confirmed incident")
            failed.add(key)
        elif key not in outside and start <= instant(row["ts"]) < end:
            unmatched.add(key)

    def group(after):
        selected = {key: row for key, (stage, row) in tasks.items() if stage == after}
        return cohort(list(selected.values()), failed.intersection(selected))

    before, after = group(False), group(True)

    def delta(field):
        if not unmatched and before[field] is not None and after[field] is not None:
            return after[field] - before[field]
        return None

    rate, cost = delta("rate"), delta("usd_per_exposure")
    if not tasks and not unmatched:
        result = "no_exposure"
    elif rate is None or min(before["exposed"], after["exposed"]) < minimum:
        result = "insufficient_evidence"
    elif rate >= 0:
        result = "review_removal"
    elif cost is None:
        result = "lower_rate_cost_unknown"
    elif cost > 0:
        result = "review_added_cost"
    else:
        result = "lower_rate"
    return {"before": before, "after": after, "unmatched": len(unmatched),
            "mean_elapsed_seconds_delta": delta("mean_elapsed_seconds"),
            "median_elapsed_seconds_delta": delta("median_elapsed_seconds"),
            "rate_delta": rate, "usd_delta_per_exposure": cost, "result": result}


def summarize(root, exposures=None, issue=None, window=None, minimum=20):
    if not root.is_dir():
        raise ValueError("missing directory")
    ledger = list(history(root, "ledger"))
    output = {"signals": histogram(history(root, "signals"), SIGNALS),
              "confirmed_entries": histogram(ledger, CATEGORIES),
              "comparison": None}
    if exposures is not None or issue is not None or window is not None:
        if not exposures or not issue or not window:
            raise ValueError("incomplete comparison options")
        output["comparison"] = compare(ledger, rows(exposures), issue, window, minimum)
    return output


def exported(data, issue, window, minimum):
    if not isinstance(data, dict) or not issue or not window:
        raise ValueError("missing comparison options or export")
    for name in ("exposures", "ledger"):
        if not isinstance(data.get(name), list):
            raise ValueError("expected exported records")
        for row in data[name]:
            if not isinstance(row, dict) or not isinstance(row.get("issue"), str) or not row["issue"].strip():
                raise ValueError("missing issue")
    return {"comparison": compare(data["ledger"], data["exposures"], issue, window, minimum)}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path, help="local learnings directory or - for rkit memory export on stdin")
    parser.add_argument("--exposures", type=Path, help="one JSON line per exposed task and issue")
    parser.add_argument("--issue", help="same stable identifier before and after deployment")
    parser.add_argument("--window", nargs=3, metavar=("START", "CHANGE", "END"),
                        help="ISO 8601 timestamps with timezone, end exclusive")
    parser.add_argument("--minimum", type=int, default=20, help="minimum tasks per cohort (default 20)")
    args = parser.parse_args()
    try:
        if args.directory == Path("-"):
            if args.exposures:
                parser.error("stdin and --exposures are mutually exclusive")
            data = exported(json.load(sys.stdin), args.issue, args.window, args.minimum)
        else:
            data = summarize(args.directory, args.exposures, args.issue, args.window, args.minimum)
        print(json.dumps(data, sort_keys=True, allow_nan=False))
    except (OSError, TypeError, KeyError, ValueError, AttributeError, OverflowError):
        parser.error("Invalid or incomplete local inputs. Check the schema and time range in learning.md.")


if __name__ == "__main__":
    main()
