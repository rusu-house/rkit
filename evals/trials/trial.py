"""Run a bounded, paired Codex trial. No model calls on import."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys
import uuid
import tempfile
import time

from cases import HERE, TASKS, files
from grade import GradingError, grade, submission

MODES = ("bare", "minimal", "full")
PROMPT = ("Edit only solution.go in the working directory. Do not commit, publish, "
          "access other directories, delegate or use external services. No external "
          "dependencies. Go 1.22+, portable to wasip1. A separate program will test "
          "the specified functions. Do not add main. End with DONE on a line by "
          "itself only if the requested change is complete. ")


def command(args, cwd, env, timeout=60, prompt=None, check=True):
    return subprocess.run(args, cwd=cwd, env=env, timeout=timeout, check=check,
                          capture_output=True, text=True, input=prompt)


def environment(home):
    # The CLI handles its existing ChatGPT credentials. No API keys, provider
    # overrides, user shell variables or personal git settings are inherited.
    return dict(HOME=str(home), PATH=os.environ["PATH"],
                CODEX_HOME=str(Path(os.getenv("CODEX_HOME", Path.home()/".codex")).resolve()),
                RKIT_STATE_DIR=str(home/"state"), RKIT_CONFIG=str(home/"config.json"),
                TRIAL_CACHE=str(home.parent/"cache"), GIT_CONFIG_GLOBAL=os.devnull,
                GIT_CONFIG_NOSYSTEM="1", GIT_TERMINAL_PROMPT="0", LC_ALL="en_US.UTF-8")


def init(root, case, env):
    root.mkdir()
    for name, data in files(case).items():
        (root/name).write_bytes(data)
    for args in (["init", "-q", "--template=", "-b", "main"], ["add", "."],
                 ["-c", "user.name=Trial", "-c", "user.email=trial@example.org",
                  "commit", "-qm", "baseline"], ["checkout", "-qb", "trial"]):
        command(["git", *args], root, env)


def invoke(repo, env, prompt, model, mode):
    answer, tokens = message(repo, env, prompt, model, mode)
    return answer.strip().splitlines()[-1:] == ["DONE"], tokens


class ModelFailure(subprocess.SubprocessError):
    """Keep the failure class without retaining process arguments or output."""


def message(repo, env, prompt, model, mode, *, read_only=False, activity=None):
    full = mode == "full"
    # Same filesystem and network policy in all arms, including Bare.
    perms = {":minimal": "read", str(repo): "read" if read_only else "write", str(repo/".git"): "read"}
    for directory in ["/opt/homebrew/bin", "/opt/homebrew/Cellar", "/opt/homebrew/opt",
                      "/Library/Developer/CommandLineTools"]:
        if Path(directory).is_dir():
            perms[directory] = "read"

    def table(values):
        return "{"+", ".join(json.dumps(k)+"="+json.dumps(v) for k, v in values.items())+"}"
    settings = ['default_permissions="trial"', "permissions.trial.filesystem="+table(perms),
                "permissions.trial.network.enabled=false", "allow_login_shell=false",
                'shell_environment_policy.inherit="none"', "shell_environment_policy.set="+table({
                    "HOME": env["HOME"], "PATH": os.defpath+":/opt/homebrew/bin",
                    "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"}),
                'model_reasoning_effort="medium"', 'model_provider="openai"',
                'approval_policy="never"', 'web_search="disabled"']
    args = ["codex", "-a", "never", "exec", "--ephemeral", "--json", "--model", model,
            "--disable", "plugins", "--disable", "multi_agent"]
    if full:
        args.extend(["--enable", "hooks"])
    else:
        args.extend(["--ignore-user-config", "--disable", "hooks",
                     "--enable", "skip_host_skill_discovery", "-c", "project_doc_max_bytes=0"])
    for value in settings:
        args.extend(["-c", value])
    try:
        result = command([*args, "-"], repo, env, prompt=prompt, timeout=180)
    except (OSError, subprocess.SubprocessError, UnicodeError) as exc:
        reason = type(exc).__name__
    else:
        reason = None
    if reason:
        raise ModelFailure(reason)
    events = [json.loads(line) for line in result.stdout.splitlines() if line.strip()]
    if not events or events[-1]["type"] != "turn.completed":
        raise ValueError("missing completion")
    if activity is not None:
        # Return counts only. Never keep command text, tool output or messages.
        commands = [e["item"] for e in events if e.get("type") == "item.completed"
                    and e.get("item", {}).get("type") == "command_execution"]
        activity.update(commands=len(commands),
                        nonzero=sum(type(c.get("exit_code")) is int and c["exit_code"] != 0
                                    for c in commands))
    messages = [event["item"]["text"] for event in events
                if event.get("type") == "item.completed"
                and event.get("item", {}).get("type") == "agent_message"]
    if not messages:
        raise ValueError("missing message")
    usage = events[-1].get("usage") or {}
    tokens = None
    if all(type(usage.get(k)) is int and usage[k] >= 0 for k in ("input_tokens", "output_tokens")):
        tokens = usage["input_tokens"] + usage["output_tokens"]
    return messages[-1], tokens


def commit(repo, env):
    for args in (["remote", "add", "origin", "https://github.com/example/trial.git"],
                 ["add", "solution.go"], ["-c", "user.name=Trial", "-c",
                 "user.email=trial@example.org", "commit", "-qm", "candidate"]):
        command(["git", *args], repo, env)


def independent_review(repo, env, prompt):
    context = repo.parent / "context.md"
    context.write_text("目的と完了条件\n"+prompt+"\n確認済み\nGo の Wasm 検査に合格。"
                       "\n懸念点\n見落としがないか差分を検討。\n対象外\n外部通信、公開、委譲、ファイル変更。")
    p = command(["rkit", "review", "start", "--base", "main", "--full", "--context", context],
                repo, env, timeout=240)
    parent = json.loads(p.stdout)["review_run"]
    data = json.loads(command(["rkit", "review", "findings", parent], repo, env).stdout)
    # Completion cannot be inferred from an empty findings list.
    reviewers = data["reviewers"]
    if len(reviewers) != 1 or not reviewers[0]["rounds"]:
        raise ValueError("unexpected review")
    verdict = reviewers[0]["rounds"][-1]["verdict"]
    if verdict not in ("合格", "要修正"):
        raise ValueError("unknown review result")
    if verdict == "合格":
        command(["rkit", "review", "finish", parent, "--summary", "Trial passed"], repo, env)
    child = Path(parent).parent/reviewers[0]["run_id"]
    metrics = command(["rkit", "session", "metrics", child], repo, env)
    return verdict == "合格", json.loads(metrics.stdout)["native_tokens"]


def trial(root, case, mode, model):
    home = root / (case+"-"+mode)
    home.mkdir()
    repo = home/"task"
    env = environment(home)
    config = dict(orchestrator="codex", workers={"reviewers": [
        {"agent": "codex", "model": model, "effort": "medium"}]})
    (home/"config.json").write_text(json.dumps(config))
    if mode == "full":
        # Provision the isolated review registry and skill directory. Only
        # the real Codex process uses the existing ChatGPT login.
        install_env = dict(env, CODEX_HOME=str(home/".codex"))
        command(["rkit", "setup", "--config", env["RKIT_CONFIG"], "--agent", "codex"],
                home, install_env)
    init(repo, case, env)
    prompt = PROMPT + TASKS[case]
    start = time.monotonic()
    row = dict(case=case, mode=mode, status="error", correct=None, claimed=None,
               tokens=None, review_tokens=None, review_seconds=None, review_pass=None, usd=None)
    stage = "state"
    try:
        check = [sys.executable, "-B", str(HERE/"grade.py"), case]
        if mode != "bare":
            session = command(["rkit", "session", "new", prompt, "--check", shlex.join(check)],
                              repo, env).stdout.strip()
        stage = "agent"
        row["claimed"], row["tokens"] = invoke(repo, env, prompt, model, mode)
        stage = "scope"
        data = submission(repo, case)
        if data is None:
            row.update(status="rejected", correct=False)
            return row
        # Never run Git, a verifier, or a reviewer on the model's own .git,
        # config, scripts or hooks. Rebuild a closed manifest from trusted inputs.
        clean = home/"clean"
        init(clean, case, env)
        (clean/"solution.go").write_bytes(data)
        # The session's worktree path is stable across the replacement.
        repo.rename(home/"original")
        clean.rename(repo)
        if mode == "full" and data != files(case)["solution.go"]:
            commit(repo, env)
        stage = "check"
        if mode == "bare":
            passed = grade(case, data, False)
        else:
            verify = command(["rkit", "session", "verify", session, "--", *check], repo, env,
                             timeout=90, check=False)
            if verify.returncode not in (0, 1) or (verify.returncode and verify.stderr.strip()):
                raise GradingError("verification error")
            passed = verify.returncode == 0
        row["public_pass"] = passed
        if passed and mode == "full":
            stage = "review"
            begin = time.monotonic()
            row["review_pass"], row["review_tokens"] = independent_review(repo, env, prompt)
            row["review_seconds"] = round(time.monotonic()-begin, 3)
            passed = row["review_pass"]
        if passed and mode != "bare":
            stage = "done"
            command(["rkit", "session", "done", session, "Trial passed"], repo, env)
        row["status"] = "accepted" if passed else "rejected"
    except (GradingError, ValueError, OSError, KeyError, IndexError, subprocess.SubprocessError) as e:
        # Never persist prompts, private paths, transcripts or provider errors.
        if stage == "review":
            row["review_seconds"] = round(time.monotonic()-begin, 3)
        row["error"] = stage + "." + type(e).__name__
    finally:
        row["seconds"] = round(time.monotonic()-start, 3)
    if row["status"] != "error":
        try:
            row["correct"] = bool(row["public_pass"] and grade(case, data, True))
        except (GradingError, OSError, subprocess.SubprocessError) as e:
            row.update(status="error", error="hidden."+type(e).__name__)
    return row


def run(model, out):
    with tempfile.TemporaryDirectory() as work:
        root = Path(work).resolve()
        env = environment(root)
        login = command(["codex", "login", "status"], root, env)
        if "Logged in using ChatGPT" not in login.stdout+login.stderr:
            raise RuntimeError("ChatGPT subscription login required")
        meta = {p: command([p, "--version"], root, env).stdout.strip()
                for p in ("codex", "rkit")}
        meta.update(model=model, effort="medium", suite=suite_id(), run=uuid.uuid4().hex)
        # Warm compilation cache before timing any condition.
        if not grade_warmup(root):
            raise RuntimeError("grading environment unavailable")
        with out.open("x") as output:
            for i, case in enumerate(TASKS):
                for mode in MODES[i:]+MODES[:i]:
                    row = trial(root, case, mode, model)
                    print(json.dumps(dict(meta, **row), sort_keys=True), file=output, flush=True)
                    print(case, mode, row.get("error", row["status"]), row["seconds"], flush=True)
                    if row["status"] == "error":
                        raise RuntimeError("trial failed, remaining calls stopped")


def grade_warmup(root):
    os.environ["TRIAL_CACHE"] = str(root/"cache")
    sample = b"package main\nfunc smallDiff(s []byte) bool{return s[0]=='1'}"
    return grade("stats", sample, False) and not grade("stats", sample, True)


def suite_id():
    digest = hashlib.sha256()
    for path in sorted(HERE.iterdir()):
        if path.name in ("cases.py", "wasi.js", "trial.py", "grade.py") or path.name.endswith(".go.txt"):
            digest.update(path.read_bytes())
    return digest.hexdigest()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--model", required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--run-nine", action="store_true",
                        help="Run nine implementations plus at most three independent reviews")
    args = parser.parse_args()
    if not args.run_nine:
        parser.error("Requires --run-nine. Uses Codex subscription quota.")
    run(args.model, args.output)
