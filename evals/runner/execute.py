"""eval を条件ごとに流し、結果を 1 回の実行のディレクトリにまとめる。"""
import datetime
import hashlib
import json
import random
import sys
import tempfile
import threading
import time
import traceback
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import ast

from runner import EVALS, ROOT, claude, load, report, rows
from runner.trial import Plumbing, Trial

FLOW_ROOT = ROOT / ".claude" / "hillclimb"
APPROVED = FLOW_ROOT / "approved.json"
SPLITS = {"train": "cases.json", "heldout": "cases-heldout.json"}
lock = threading.Lock()
_modules = {}


def names():
    return sorted(d.name for d in EVALS.iterdir() if (d / "eval.py").exists())


def module(name):
    if name not in _modules:
        if name not in names():
            sys.exit(f"eval が見つかりません: {name}（あるもの: {', '.join(names())}）")
        _modules[name] = load(EVALS / name / "eval.py", "evals_" + name.replace("-", "_"))
    return _modules[name]


def cases(name, split):
    path = EVALS / name / SPLITS[split]
    return json.loads(path.read_text()) if path.exists() else []


def select(name, split, only, tag):
    return [c for c in cases(name, split) if (not only or c["id"] in only) and (not tag or tag in c.get("tags", []))]


def shared(name):
    """eval.py の SHARED（ほかの eval から使うファイル）を、コードを実行せずに読む。"""
    for node in ast.parse((EVALS / name / "eval.py").read_text()).body:
        targets = node.targets if isinstance(node, ast.Assign) else [node.target] if isinstance(node, ast.AnnAssign) else []
        if any(getattr(t, "id", None) == "SHARED" for t in targets) and node.value is not None:
            return ast.literal_eval(node.value)
    return []


def _harness_files(name):
    files = [EVALS / "run.py", *(EVALS / "runner").glob("*.py"), *(EVALS / name).rglob("*"),
             *(EVALS / p for p in shared(name))]
    return sorted(p for p in files if p.is_file() and p.suffix != ".md" and not p.name.startswith("test_")
                  and "__pycache__" not in p.parts)


def harness_sha(name):
    h = hashlib.sha256()
    for p in _harness_files(name):
        h.update(str(p.relative_to(EVALS)).encode() + b"\0" + p.read_bytes() + b"\0")
    return h.hexdigest()


def approve(evals):
    approved = json.loads(APPROVED.read_text()) if APPROVED.exists() else {}
    for name in evals:
        approved[name] = harness_sha(name)
        print(f"承認を記録しました: {name} {approved[name][:12]}")
    APPROVED.parent.mkdir(parents=True, exist_ok=True)
    APPROVED.write_text(json.dumps(approved, indent=1) + "\n")


def check_approved(evals):
    unknown = [name for name in evals if name not in names()]
    if unknown:
        sys.exit(f"eval が見つかりません: {', '.join(unknown)}（あるもの: {', '.join(names())}）")
    approved = json.loads(APPROVED.read_text()) if APPROVED.exists() else {}
    stale = [name for name in evals if approved.get(name) != harness_sha(name)]
    if stale:
        sys.exit(f"ランナーかケースが承認時から変わっています: {', '.join(stale)}。"
                 f"内容を確かめてから python3 evals/run.py --approve {' '.join(stale)} を実行してください。")


def conditions(evals, arms, opts):
    return {
        "evals": {name: harness_sha(name) for name in evals},
        "arms": {arm: {"plugin": str(path), "sha": claude.plugin_sha(path), "rkit": claude.hook_binary_sha(path)}
                 for arm, path in arms.items()},
        "model": opts["model"], "reps": opts["reps"], "splits": opts["splits"],
        "only": sorted(opts["only"]), "tag": opts["tag"],
        "claude": claude.version(),
    }


def start(evals, arms, opts):
    check_approved(evals)
    if not any(select(name, split, opts["only"], opts["tag"]) for name in evals for split in opts["splits"]):
        sys.exit("指定した id・タグ・ケースの区分に合うケースがありません。")
    cond = conditions(evals, arms, opts)
    out = FLOW_ROOT / datetime.datetime.now().strftime("%Y%m%d-%H%M%S")
    out.mkdir(parents=True)
    (out / "conditions.json").write_text(json.dumps(cond, ensure_ascii=False, indent=1) + "\n")
    execute(out, cond, opts["jobs"])
    return out


def resume(out, jobs):
    saved = json.loads((out / "conditions.json").read_text())
    check_approved(saved["evals"])
    arms = {arm: Path(v["plugin"]) for arm, v in saved["arms"].items()}
    opts = {k: saved[k] for k in ("model", "reps", "splits", "tag")} | {"only": set(saved["only"])}
    now = conditions(list(saved["evals"]), arms, opts)
    changed = [k for k in now if now[k] != saved[k]]
    if changed:
        sys.exit(f"{out} を測ったときと条件が違います: {', '.join(changed)}。新しい実行として流してください。")
    execute(out, saved, jobs)


def execute(out, cond, jobs):
    arms = {arm: Path(v["plugin"]) for arm, v in cond["arms"].items()}
    only, tasks = set(cond["only"]), []
    for name in cond["evals"]:
        (out / name).mkdir(exist_ok=True)
        done = {(r["arm"], r["case"], r["rep"]) for r in rows(out / name / "results.jsonl")}
        for split in cond["splits"]:
            for case in select(name, split, only, cond["tag"]):
                tasks += [(name, split, case, rep, arm) for rep in range(cond["reps"]) for arm in arms
                          if (arm, case["id"], rep) not in done]
    random.Random(0).shuffle(tasks)
    work_root = Path(tempfile.gettempdir()) / "rkit-evals" / out.name
    work_root.mkdir(parents=True, exist_ok=True)
    print(f"{len(tasks)} 件を実行します。結果: {out}", flush=True)
    t0 = time.monotonic()
    pool = ThreadPoolExecutor(jobs)
    try:
        futures = [pool.submit(one, out, name, split, case, rep, arm, arms[arm], cond["model"], work_root)
                   for name, split, case, rep, arm in tasks]
        for fut in futures:
            fut.result()
    except KeyboardInterrupt:
        claude.stop_all()
        pool.shutdown(wait=False, cancel_futures=True)
        sys.exit(f"中断しました。結果の無い試行は python3 evals/run.py --resume {out} で流せます。")
    pool.shutdown()
    print(f"所要 {time.monotonic() - t0:.0f}s", flush=True)
    report.write(out)


def append(path, row):
    with lock, open(path, "a") as f:
        f.write(json.dumps(row, ensure_ascii=False) + "\n")


def grade(mod, case, observed):
    return {k: bool(v) for k, v in mod.grade(case, observed).items()}


def one(out, name, split, case, rep, arm, plugin, model, work_root, attempts=3):
    mod, key = module(name), {"eval": name, "arm": arm, "split": split, "case": case["id"], "rep": rep}
    label = f"{name} {arm} " + ("保留ケース" if split == "heldout" else f"{case['id']} rep{rep}")
    for attempt in range(1, attempts + 1):
        if claude.STOPPED.is_set():
            return
        trial = Trial(tempfile.mkdtemp(prefix="run_", dir=work_root), plugin, arm, model)
        try:
            observed = mod.run(case, trial)
            if claude.STOPPED.is_set():
                return
            checks = grade(mod, case, observed)
        except Plumbing as e:
            if claude.STOPPED.is_set():
                return
            append(out / name / "errors.jsonl", {**key, "attempt": attempt, "kind": e.kind, "detail": e.detail,
                                                  **trial.record(), "work": str(trial.work)})
            print(f"{label} 実行環境の失敗: {e.kind}", flush=True)
            if e.retry and attempt < attempts:
                claude.STOPPED.wait(min(60, 5 * 2 ** attempt) * random.uniform(0.5, 1.5))
                continue
            return
        except Exception:
            append(out / name / "errors.jsonl", {**key, "attempt": attempt, "kind": "eval_error",
                                                  "detail": traceback.format_exc()[-2000:], **trial.record(),
                                                  "work": str(trial.work)})
            print(f"{label} eval のコードが失敗しました", flush=True)
            return
        passed = all(checks.values()) if checks else None
        traces = out / name / "traces" / arm
        traces.mkdir(parents=True, exist_ok=True)
        (traces / f"{case['id']}_rep{rep}.json").write_text(json.dumps(trial.trace, ensure_ascii=False, indent=1))
        append(out / name / "results.jsonl", {**key, "checks": checks, "pass": passed, "observed": observed,
                                              **trial.record(), "attempt": attempt, "work": str(trial.work)})
        failed = [k for k, v in checks.items() if not v]
        mark = "記録" if passed is None else "合格" if passed else "不合格: " + ", ".join(failed)
        print(f"{label} {mark if split == 'train' else '合格' if passed else '不合格'} {trial.latency_s:.0f}s", flush=True)
        return


def regrade(out):
    """記録した観測を今の grade で採点し直し、記録と判定が一致した割合を出す。"""
    for name in json.loads((out / "conditions.json").read_text())["evals"]:
        mod = module(name)
        by_id = {c["id"]: c for split in SPLITS for c in cases(name, split)}
        recorded = rows(out / name / "results.jsonl")
        differ = []
        for r in recorded:
            now = grade(mod, by_id[r["case"]], r["observed"])
            if now != r["checks"]:
                differ.append((r, now))
        print(f"{name}: {len(recorded) - len(differ)}/{len(recorded)} 回で判定が一致")
        hidden = [d for d in differ if d[0]["split"] == "heldout"]
        if hidden:
            print(f"  保留ケースで {len(hidden)} 回（内訳は出さない）")
        for r, now in [d for d in differ if d[0]["split"] != "heldout"]:
            changed = sorted(k for k in now.keys() | r["checks"].keys() if now.get(k) != r["checks"].get(k))
            print(f"  {r['arm']} {r['case']} rep{r['rep']}: {', '.join(changed)}")
