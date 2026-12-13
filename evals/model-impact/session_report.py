"""Aggregate explicitly selected local Codex rollout JSONL files. No model calls."""
import argparse
import json
import math
from dataclasses import dataclass
from pathlib import Path

from matrix_report import usage


def fields(row):
    """Discard free text, tool arguments and outputs as each object is decoded."""
    return {k: v for k, v in row.items() if k in {
        "type", "payload", "id", "source", "subagent", "forked_from_id",
        "turn_id", "model", "info", "total_token_usage", "name",
        "input_tokens", "cached_input_tokens", "output_tokens",
    }}


@dataclass
class Turn:
    id: str
    model: str = ""
    messages: int = 0
    asked: bool = False
    measured: bool = False


@dataclass
class Sample:
    child: bool
    unknown_source: bool
    started: int = 0
    aborted: int = 0
    unfinished: int = 0
    eligible: int = 0
    steered: int = 0
    asked: int = 0
    missing_usage: int = 0
    missing_price: bool = False
    tokens: tuple = (0, 0, 0)
    usd: float = 0.0

    def finish(self, turn, end):
        self.unfinished += end is None
        self.aborted += end == "turn_aborted"
        self.missing_usage += not turn.measured
        if not self.child and not self.unknown_source and end and turn.messages:
            self.eligible += 1
            self.steered += turn.messages > 1
            self.asked += turn.asked

    def count(self, turn, info, prices):
        # Rate-limit notifications can carry no usage or repeat a snapshot.
        if info is None:
            return
        counts = tuple(usage({"usage": info["total_token_usage"]}))
        delta = [n - old for n, old in zip(counts, self.tokens)]
        if min(delta) < 0:
            raise ValueError
        if not any(delta):
            return
        self.tokens = counts
        if turn:
            turn.measured = True
        rates = prices.get(turn.model) if turn and turn.model else None
        if rates is None:
            self.missing_price = True
        else:
            self.usd += sum(n * rate for n, rate in zip(delta, rates)) / 1_000_000


def read_session(path, prices, seen):
    sample = turn = None
    turns = set()
    if path.is_symlink() or not path.is_file():
        raise ValueError
    with path.open("rb") as stream:
        for line in stream:
            row = json.loads(line, object_hook=fields)
            kind, data = row["type"], row["payload"]
            if kind == "session_meta":
                sid = data["id"]
                if sample or not isinstance(sid, str) or not sid or sid in seen or data.get("forked_from_id"):
                    raise ValueError
                seen.add(sid)
                source = data.get("source")
                child = isinstance(source, dict) and "subagent" in source
                sample = Sample(child, not child and not (isinstance(source, str) and source))
                continue
            if not sample:
                raise ValueError
            if kind == "turn_context" and turn:
                if data.get("turn_id", turn.id) != turn.id:
                    raise ValueError
                turn.model = data.get("model", "")
            if kind == "response_item" and turn and data.get("type") == "function_call":
                turn.asked |= data.get("name") in ("request_user_input", "request_user_input_async")
            if kind != "event_msg":
                continue
            event = data["type"]
            if event == "task_started":
                if turn:
                    sample.finish(turn, None)
                tid = data["turn_id"]
                if not isinstance(tid, str) or not tid or tid in turns:
                    raise ValueError
                turns.add(tid)
                turn = Turn(tid)
                sample.started += 1
            elif event == "token_count":
                sample.count(turn, data.get("info"), prices)
            elif event == "user_message" and turn:
                turn.messages += 1
            elif event in ("task_complete", "turn_aborted"):
                if not turn or data.get("turn_id", turn.id) != turn.id:
                    raise ValueError
                sample.finish(turn, event)
                turn = None
    if not sample or not sample.started:
        raise ValueError
    if turn:
        sample.finish(turn, None)
    return sample


def report(paths, prices, accepted=None):
    if accepted is not None and (type(accepted) is not int or accepted < 0):
        raise ValueError
    if not isinstance(prices, dict) or any(
        not isinstance(rates, list) or len(rates) != 3 or
        any(type(v) not in (int, float) or not math.isfinite(v) or v < 0 for v in rates)
        for rates in prices.values()
    ):
        raise ValueError
    seen = set()
    samples = [read_session(path, prices, seen) for path in paths]
    if not samples:
        raise ValueError

    def total(key):
        return sum(getattr(s, key) for s in samples)

    eligible = total("eligible")
    steered = total("steered")
    complete = not (total("missing_usage") or total("unfinished"))
    estimate = total("usd") if complete and not total("missing_price") else None
    fresh, cached, output = (sum(ns) for ns in zip(*(s.tokens for s in samples)))
    return dict(
        sessions=len(samples), child_sessions=total("child"), turns=total("started"),
        unknown_source_sessions=total("unknown_source"), aborted=total("aborted"), unfinished=total("unfinished"),
        eligible_turns=eligible, excluded_turns=total("started") - eligible,
        steered_turns=steered, intervention_proxy=steered / eligible if eligible else None,
        question_turns=total("asked"), missing_usage_turns=total("missing_usage"),
        unpriced_sessions=total("missing_price"),
        observed_tokens=dict(fresh=fresh, cached=cached, output=output),
        estimated_usd=estimate, accepted=accepted,
        estimated_usd_per_accepted=estimate / accepted if accepted and estimate is not None else None,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("records", nargs="+", type=Path)
    parser.add_argument("--prices", type=Path)
    parser.add_argument("--accepted", help="集計期間内に、別途受け入れを確認した依頼の件数")
    args = parser.parse_args()
    try:
        prices = json.loads(args.prices.read_bytes()) if args.prices else {}
        accepted = int(args.accepted) if args.accepted is not None else None
        print(json.dumps(report(args.records, prices, accepted), allow_nan=False))
    except (OSError, ValueError, TypeError, KeyError, AttributeError, OverflowError, RecursionError):
        parser.error("Invalid records. Check format, duplicates, cumulative totals, and rates.")


if __name__ == "__main__":
    main()
