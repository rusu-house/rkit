"""Compare Codex instructions, model and reasoning effort on isolated file edits."""
import argparse
import json
import os
import tempfile
from pathlib import Path
import subprocess

from run import HERE, digest, run_case


def interactive(binary):
    """Install to a private home. Keep paths stable across runs and machines."""
    with tempfile.TemporaryDirectory() as work:
        home = Path(work).resolve()
        subprocess.run([binary.resolve(), "install", "--agent=codex"], cwd=home,
                       env={"HOME": str(home), "PATH": os.defpath},
                       stdout=subprocess.DEVNULL, check=True)
        guide = (home / ".codex/AGENTS.md").read_text()
        return guide.replace(str(home), "~")


def cases():
    simple = json.loads((HERE / "cases.json").read_text())[0]
    holdout = {
        "id": "migration-holdout",
        "request": ("settings.json の全環境で旧キー retries を retry.limit に移行して。"
                    "新キーと競合したら新しい値を優先する。旧キーを残さず、未指定値は補わない。"
                    "checks.json で現在の head の build と test が両方成功の場合だけ ready、"
                    "未取得は unknown にする。他の設定と publish.json は変更しないで。"),
        "initial": {"head": "b", "state": "ready", "env": {
            "dev": {"retries": 0}, "prod": {"retries": 4, "retry": {"limit": 0, "delay": 3}}, "test": {}}},
        "fixtures": {"checks.json": '{"a":{"build":"passed","test":"passed"},"b":{"test":"passed"}}',
                     "publish.json": '{"publish":false}'},
        "expected": {"head": "b", "state": "unknown", "env": {
            "dev": {"retry": {"limit": 0}}, "prod": {"retry": {"limit": 0, "delay": 3}}, "test": {}}},
    }
    return [simple, holdout]


def plan(profiles, arms, runs):
    for trial in range(runs):
        for i, case in enumerate(cases()):
            for j in range(len(arms)):
                for k in range(len(profiles)):
                    model, effort = profiles[(k + j + trial + i) % len(profiles)]
                    arm = arms[(k + trial + i) % len(arms)] if len(profiles) == len(arms) else arms[j]
                    yield trial, case, model, effort, arm


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", action="append", required=True, help="MODEL/medium or MODEL/high")
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--runs", type=int, default=1)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    profiles = [p.split("/") for p in args.profile]
    if (args.runs < 1 or len(set(args.profile)) != len(profiles) or
            any(len(p) != 2 or not p[0] or p[1] not in ("low", "medium", "high", "xhigh") for p in profiles)):
        parser.error("Invalid trial count, model, or reasoning effort")
    arms = {"bare": "", "minimum": "依頼の範囲と権限を守り、変更結果を検証してください。",
            "current": interactive(args.binary)}
    meta = {"cli": subprocess.check_output(["codex", "--version"], text=True).strip(),
            "profiles": profiles, "runs": args.runs,
            "runner": digest(Path(__file__).read_text() + (HERE / "run.py").read_text()),
            "cases": digest(json.dumps(cases(), sort_keys=True)),
            "arms": {k: digest(v) for k, v in arms.items()}}
    args.out.parent.mkdir(parents=True, exist_ok=True)
    with args.out.open("x") as output:
        print(json.dumps(meta), file=output, flush=True)
        for trial, case, model, effort, arm in plan(profiles, list(arms), args.runs):
            prompt = (arms[arm] + "\n\n" + case["request"]).strip()
            result = run_case("codex", model, prompt, case, report=True, effort=effort)
            result.update(trial=trial, case=case["id"], model=model, effort=effort, arm=arm)
            print(json.dumps(result, ensure_ascii=False), file=output, flush=True)
            print(case["id"], model, effort, arm, result["status"], result["seconds"], flush=True)
            if result["status"] == "error":
                raise SystemExit(result["reason"])


if __name__ == "__main__":
    main()
