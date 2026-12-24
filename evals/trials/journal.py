"""Append-only measurements. An interrupted block must never turn into a fresh first success."""
import json
from pathlib import Path

from trial import ModelFailure


class Incomplete(ValueError):
    pass


def parse_json(raw):
    def unique(pairs):
        obj = dict(pairs)
        if len(obj) != len(pairs):
            raise ValueError("duplicate field")
        return obj

    def invalid(value):
        raise ValueError("invalid constant")

    return json.loads(raw, object_pairs_hook=unique, parse_constant=invalid)


def read(path):
    meta, *events = [parse_json(s) for s in Path(path).read_text().splitlines()]
    if "journal" not in meta:
        # Archived measurements use one row per complete trial.
        return meta, events
    if meta["journal"] != 1:
        raise ValueError("unrecognized journal")
    rows = []
    active = None
    for record in events:
        kind = record["event"]
        if kind == "start" and active is None:
            active = {k: record[k] for k in ("run", "case", "arm")}
            active["attempts"] = []
        elif kind == "attempt" and active is not None:
            active["attempts"].append(record["data"])
        elif kind == "finish" and active is not None and active["attempts"]:
            rows.append(active)
            active = None
        elif kind == "error":
            raise Incomplete("failed trial, keep its log and start a separate comparison")
        else:
            raise ValueError("invalid trial history")
    if active is not None:
        raise Incomplete("interrupted trial, keep its log and start a separate comparison")
    return meta, rows


def execute(args, header, order, measure):
    meta = dict(header, journal=1)
    order = list(order)
    seen = []
    if args.resume:
        old, rows = read(args.out)
        seen = [(r["run"], r["case"], r["arm"]) for r in rows]
        if old != meta or seen != order[:len(seen)]:
            raise ValueError("inputs or measurement order changed")
    with args.out.open("a" if args.resume else "x") as stream:
        def append(row):
            print(json.dumps(row, allow_nan=False), file=stream, flush=True)

        if not args.resume:
            append(meta)
        for i, name, arm in order[len(seen):]:
            append(dict(event="start", run=i, case=name, arm=arm))
            count = 0

            def record(step):
                nonlocal count
                append(dict(event="attempt", data=step))
                count += 1

            try:
                measure(name, arm, record)
                if not count:
                    raise ValueError("no measurements")
            except (Exception, KeyboardInterrupt) as exc:
                model = isinstance(exc, ModelFailure)
                reason = str(exc) if model else type(exc).__name__
                append(dict(event="error", stage="model" if model else "measure", reason=reason,
                            next_attempt=count+1))
            else:
                append(dict(event="finish"))
                print(i, name, arm, count, flush=True)
                continue
            raise Incomplete("measurement failed: "+reason)


def cli(main):
    try:
        return main()
    except Incomplete as err:
        message = str(err)
    except (Exception, KeyboardInterrupt) as err:
        # CLI arguments, model replies, paths and subprocess output stay private.
        message = "evaluation setup or execution failed: "+type(err).__name__
    raise SystemExit(message)
