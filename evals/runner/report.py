"""1 回の実行の結果から、eval をまたいだ判定のページ（report.md）を作る。

保留ケースは合格率と判定だけを出し、ケースや検査ごとの内訳は出さない。改善する担当が読んでも合わせ込めないようにする。
"""
import json
import statistics
from collections import defaultdict

from runner import rows, stats

SPLIT_NAMES = {"train": "学習用", "heldout": "保留"}


def _pct(p):
    return f"{p:.0%}"


def _pt(d):
    return f"{float(d) * 100:+.0f}pt"


def _by_case(rows):
    out = defaultdict(dict)
    for r in rows:
        if r["pass"] is not None:
            out[r["case"]][r["rep"]] = r["pass"]
    return out


def _failed(errors, results):
    """最後まで結果が出ず、失敗だけが残った試行の数。"""
    ok = {(r["arm"], r["case"], r["rep"]) for r in results}
    return len({(e["arm"], e["case"], e["rep"]) for e in errors} - ok)


def build(out):
    from runner.execute import cases, module
    cond = json.loads((out / "conditions.json").read_text())
    arms = list(cond["arms"])

    def case_ids(split):
        return {c["id"] for name in cond["evals"] for c in cases(name, split)}

    train_ids, heldout_ids = case_ids("train"), case_ids("heldout")
    shown = [i for i in cond["only"] if i in train_ids]
    hidden = sum(i in heldout_ids and i not in train_ids for i in cond["only"])
    lines = [f"# 評価の結果 {out.name}", "",
             f"モデル {cond['model']}、各ケース {cond['reps']} 回。条件: "
             + "、".join(f"{a}（{v['plugin']}）" for a, v in cond["arms"].items()), ""]
    if cond["only"] or cond["tag"]:
        lines += [f"ケースを絞った: id={','.join(shown) or '-'}{f'（ほかに保留ケース {hidden} 件）' if hidden else ''} "
                  f"tag={cond['tag'] or '-'}", ""]
    for name in cond["evals"]:
        results, errors = rows(out / name / "results.jsonl"), rows(out / name / "errors.jsonl")
        lines += [f"## {name}", ""] + _scores(arms, cond["splits"], results, errors)
        train = [r for r in results if r["split"] == "train"]
        lines += _checks(arms, train) + _flips(arms, train) + _usage(arms, results, errors)
        summarize = getattr(module(name), "summarize", None)
        by_id = {c["id"]: c for c in cases(name, "train")}
        for arm in arms if summarize else []:
            extra = summarize([r for r in train if r["arm"] == arm], by_id)
            if extra:
                lines += [f"### {arm} の内訳（学習用）", "", *extra, ""]
    return "\n".join(lines) + "\n"


def _scores(arms, splits, results, errors):
    table = ["| ケース | 条件 | 合格 | 95% 信頼区間 | 実行環境の失敗 |", "|---|---|---|---|---|"]
    compare = ["| ケース | 比較 | 差 | 95% 信頼区間 | 判定 |", "|---|---|---|---|---|"]
    notes, verdicts = [], {}
    for split in splits:
        mine = [r for r in results if r["split"] == split]
        err = [e for e in errors if e["split"] == split]
        rates = {}
        for arm in arms:
            scored = [r for r in mine if r["arm"] == arm and r["pass"] is not None]
            failed = _failed([e for e in err if e["arm"] == arm], [r for r in mine if r["arm"] == arm])
            total = failed + len([r for r in mine if r["arm"] == arm])
            rates[arm] = failed / total if total else 0.0
            w = stats.wilson(sum(r["pass"] for r in scored), len(scored))
            score = f"{sum(r['pass'] for r in scored)}/{len(scored)}（{_pct(w[0])}）" if w else "なし"
            interval = f"{_pct(w[1])}〜{_pct(w[2])}" if w else "-"
            table.append(f"| {SPLIT_NAMES[split]} | {arm} | {score} | {interval} | {failed} |")
            if arm == arms[0] and split == "train" and w and w[0] >= stats.HEADROOM and len(arms) > 1:
                notes.append(f"- {arm} の学習用が {_pct(w[0])} で、品質の伸びしろが小さい。費用や時間で比べる。")
        base = _by_case([r for r in mine if r["arm"] == arms[0]])
        for arm in arms[1:]:
            diff = stats.paired_diff(base, _by_case([r for r in mine if r["arm"] == arm]))
            v = stats.verdict(diff, [rates[arms[0]], rates[arm]])
            verdicts[(split, arm)] = v
            shown = (_pt(diff[0]), f"{_pt(diff[1])}〜{_pt(diff[2])}（{diff[3]} ケース）") if diff else ("-", "-")
            compare.append(f"| {SPLIT_NAMES[split]} | {arm} − {arms[0]} | {shown[0]} | {shown[1]} | {v} |")
    for arm in arms[1:]:
        if verdicts.get(("train", arm)) == "改善" and verdicts.get(("heldout", arm)) == "差なし":
            notes.append(f"- {arm} は学習用だけが改善し、保留は差なし。ケースへの合わせ込みを疑う。")
    out = table + [""]
    if len(arms) > 1:
        out += compare + [""]
    return out + (notes + [""] if notes else [])


def _checks(arms, train):
    names = sorted({k for r in train for k in r["checks"]})
    if len(names) < 2:
        return []
    out = ["| 検査（学習用） | " + " | ".join(arms) + " |", "|---|" + "---|" * len(arms)]
    for check in names:
        cells = []
        for arm in arms:
            vals = [r["checks"][check] for r in train if r["arm"] == arm and check in r["checks"]]
            cells.append(f"{sum(vals)}/{len(vals)}" if vals else "-")
        out.append(f"| {check} | " + " | ".join(cells) + " |")
    return out + [""]


def _flips(arms, train):
    if len(arms) < 2:
        return []
    base = _by_case([r for r in train if r["arm"] == arms[0]])
    out = []
    for arm in arms[1:]:
        pairs = stats.paired(base, _by_case([r for r in train if r["arm"] == arm]))
        moved = [(c, b, o) for c, (b, o) in pairs.items() if sum(b) != sum(o)]
        if moved:
            out += [f"{arm} で合格の回数が変わったケース（学習用）: "
                    + "、".join(f"{c} {sum(b)}/{len(b)}→{sum(o)}/{len(o)}" for c, b, o in moved), ""]
    return out


def _token_total(attempts, key):
    return sum(row["usage"].get(key, 0) for row in attempts)


def _usage(arms, results, errors):
    """使用量・費用・使用量が一部だけの回数は、失敗して試し直した試行の分も含めて数える。試行の数と時間は結果の出た試行だけ。"""
    out = ["| 条件 | 試行 | 入力トークン | 出力トークン | 費用 | 時間の中央値 | 使用量が一部だけ | ターンの上限 |",
           "|---|---|---|---|---|---|---|---|"]
    for arm in arms:
        mine = [r for r in results if r["arm"] == arm]
        spent = mine + [e for e in errors if e["arm"] == arm and "usage" in e]
        if not spent:
            continue
        latency = f"{statistics.median(r['latency_s'] for r in mine):.0f}s" if mine else "-"
        inputs = sum(_token_total(spent, key)
                     for key in ("input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"))
        outputs = _token_total(spent, "output_tokens")
        costs = [r["cost_usd"] for r in spent if r["cost_usd"] is not None]
        cost = f"${sum(costs):.2f}" + ("" if len(costs) == len(spent) else f"（{len(costs)}/{len(spent)} 回分）")
        out.append(f"| {arm} | {len(mine)} | {inputs:,} | {outputs:,} | {cost} | "
                   f"{latency} | {sum(r['usage_partial'] for r in spent)} | {sum(r['turn_cap_hit'] for r in mine)} |")
    return out + ["", "途中で打ち切った試行は、使用量が打ち切りまでの分だけで、費用は記録されない。"
                  "費用や時間で比べるときは、打ち切りの無い eval かケースで比べる。", ""]


def write(out):
    text = build(out)
    (out / "report.md").write_text(text)
    print(text)
