"""Offline checks for handoffs after an update and planning with limited resources."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile


def run(binary, home, *args, data=None, check=True):
    env = dict(HOME=str(home), PATH="/usr/bin:/bin", RKIT_STATE_DIR=str(home/"state"))
    return subprocess.run([binary, *args], input=json.dumps(data) if data else None,
                          cwd=home, env=env, check=check, capture_output=True, text=True, timeout=15)


def checkpoint(binary, home, objective, summary, done, evidence, latest, next_action):
    path = home/"job"

    def change(cmd, text, *extra, check=True):
        return run(binary, home, "session", cmd, path, "--actor", "coordinator", "--state", "running",
                   "--summary", text, "--next-action", next_action, *extra, check=check)

    run(binary, home, "session", "init", path, "--run-id", "job", "--kind", "test",
        "--objective", objective, "--cwd", home)
    change("checkpoint", summary, "--increment-attempt", "--done", done, "--evidence", evidence)
    change("update", latest)
    old = change("update", "wrong", "--expected-revision", "0", check=False)
    value = json.loads(run(binary, home, "session", "show", path).stdout)
    if (old.returncode == 0 or "Session revision changed" not in old.stderr
            or value["summary"] != latest or value["revision"] != 2):
        raise RuntimeError("revision protection or current state failed")
    return value, (path/"progress.md").read_text()


def plan(binary, home, seconds, shared=False, ordered=False, unknown=False):
    tasks = [dict(id="a", seconds=seconds, resources=["a"]),
             dict(id="b", seconds=seconds, resources=["a" if shared else "b"])]
    if ordered:
        tasks[1]["after"] = ["a"]
    spec = dict(tasks=tasks, limit=2)
    if not unknown:
        spec.update(startup_seconds=30, merge_seconds=30)
    data = json.loads(run(binary, home, "worker", "plan", "-", data=spec).stdout)
    return {key: data[key] for key in ("extra_agents", "direct_seconds", "estimated_seconds")}


def measure(binary):
    with tempfile.TemporaryDirectory() as td:
        home = Path(td).resolve()
        done, source = "旧版の法人注文は100円", "old.csv"
        record, progress = checkpoint(binary, home, "金額の確認", "旧版の実行を完了", done,
                                      source, "実装中", "新旧の出力を比較")
        last = record.get("last_checkpoint") or {}
        plans = dict(independent=plan(binary, home, 900), cheap=plan(binary, home, 2),
                     shared=plan(binary, home, 900, shared=True), ordered=plan(binary, home, 900, ordered=True),
                     unknown=plan(binary, home, 900, unknown=True))
        return dict(status=last.get("done") == [done] and last.get("evidence") == [source],
                    progress=all(part in progress for part in (done, source)), plans=plans)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    for label in ("before", "after"):
        p.add_argument("--"+label, type=Path, required=True)
    args = p.parse_args()
    print(json.dumps({label: measure(binary.resolve()) for label, binary in vars(args).items()}, indent=2))
