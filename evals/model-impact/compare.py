"""1 回分の結果を集計する。同じ課題と指示ならモデルごとに比較する。"""
import argparse
import json
from pathlib import Path
from statistics import mean


def load(path):
    header, *rows = [json.loads(line) for line in path.read_text().splitlines()]
    arms = set(header["guidance"])
    if arms not in ({"control", "candidate"}, {"control", "interactive", "autonomous"}):
        raise ValueError(f"{path}: Incomplete comparison parameters")
    expected = {(case, arm, trial) for case in header["cases"] for arm in arms
                for trial in range(1, header["runs"]+1)}
    observed = [(row["case"], row["arm"], row["trial"]) for row in rows]
    if not expected or len(observed) != len(expected) or set(observed) != expected:
        raise ValueError(f"{path}: Incomplete or duplicate trials")
    if any(row["status"] not in ("pass", "fail") for row in rows):
        raise ValueError(f"{path}: Trial execution failed")
    if "autonomous" in arms and not all(r.get("answer") and type(r.get("asks")) is bool for r in rows):
        raise ValueError(f"{path}: Missing final response")
    return header, rows


def check_pair(old, new):
    for key in ("agent", "cases", "runs", "suite_sha256", "runner_sha256"):
        if old[key] != new[key]:
            raise ValueError(f"Comparison parameter differs: {key}")
    if set(old["guidance"]) != set(new["guidance"]):
        raise ValueError("Instruction sets differ")
    for arm in old["guidance"]:
        if old["guidance"][arm]["sha256"] != new["guidance"][arm]["sha256"]:
            raise ValueError(f"Instruction text differs for {arm}")


def totals(rows):
    keys = sorted(set().union(*(r["usage"] for r in rows)))
    result = {}
    for key in keys:
        values = [r["usage"].get(key) for r in rows]
        if any(type(v) is int for v in values):
            result[key] = sum(values) if all(type(v) is int for v in values) else None
    costs = [r.get("cost_usd") for r in rows]
    result["cost_usd"] = sum(costs) if all(type(c) in (float, int) for c in costs) else None
    return result


def show(header, rows, details):
    print(header["model"], header["cli"])
    measured = "autonomous" in header["guidance"]
    for case in [None, *header["cases"]]:
        if case and measured and not details:
            continue
        selection = [r for r in rows if case is None or r["case"] == case]
        scores, durations = {}, {}
        for arm in header["guidance"]:
            trials = [r for r in selection if r["arm"] == arm]
            passed = sum(r["status"] == "pass" for r in trials)
            scores[arm] = passed / len(trials)
            durations[arm] = mean(r["seconds"] for r in trials)
            info = [case or "全体", arm, f'ファイル検査 {passed}/{len(trials)}', f'{durations[arm]:.1f} 秒/回']
            if measured:
                info.extend([f'質問候補 {sum(r["asks"] for r in trials)} 件',
                             f'平均 {mean(len(r["answer"]) for r in trials):.0f} 文字'])
            usage = totals(trials)
            if header["agent"] == "codex" and all(usage.get(k) is not None for k in ("input_tokens", "cached_input_tokens")):
                info.append(f'キャッシュされていない入力トークンの合計 {usage["input_tokens"]-usage["cached_input_tokens"]:,}')
            print(*info)
            if details or not measured:
                print("  合計使用量", usage)
            if case and details and measured:
                for r in trials:
                    print(f'  試行 {r["trial"]}', r["answer"])
        for arm in sorted(scores.keys() - {"control"}):
            print(" ", arm, f'対照条件との合格率の差 {(scores[arm]-scores["control"])*100:+.1f} ポイント',
                  f'時間差 {durations[arm]-durations["control"]:+.1f} 秒/回')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("old", type=Path)
    parser.add_argument("new", type=Path, nargs="?")
    parser.add_argument("--details", action="store_true", help="試行別の回答と課題別の使用量も表示")
    args = parser.parse_args()
    try:
        batches = [load(args.old)]
        if args.new:
            batches.append(load(args.new))
            check_pair(batches[0][0], batches[1][0])
    except (OSError, ValueError, KeyError, TypeError) as exc:
        parser.error(str(exc))
    for header, rows in batches:
        show(header, rows, args.details)


if __name__ == "__main__":
    main()
