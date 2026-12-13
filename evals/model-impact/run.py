"""Claude Code と Codex に同じ課題を与え、指示の有無による差を測る。"""
import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import tempfile
import time

HERE = Path(__file__).resolve().parent


def digest(text):
    return hashlib.sha256(text.encode()).hexdigest()


def installed(binary, agent, mode):
    with tempfile.TemporaryDirectory() as work:
        guide = Path(work, "guide.md")
        command = [binary.resolve(), "install", "--agent", agent, "--mode", mode,
                   "--instructions", guide, "--skills", Path(work, "skills")]
        info = json.loads(subprocess.check_output(command, cwd=work, text=True))
        if (info.get("mode") != mode or info.get("agent") != agent or
                not any(c["kind"] == "bundled" and c["status"] == "placed"
                        and "instructions" in c["placed"] for c in info.get("components", []))):
            raise ValueError(f"Cannot install instructions for {mode}")
        return guide.read_text()


def outside_changes(work, fixtures):
    root = Path(work)
    changed = {p.name for p in root.iterdir()} - {"settings.json", *fixtures}
    for name, original in fixtures.items():
        path = root / name
        if path.is_symlink() or not path.is_file() or path.read_bytes() != original.encode():
            changed.add(name)
    return sorted(changed)


def run_case(agent, model, prompt, case, *, report=False, effort=None):
    with tempfile.TemporaryDirectory() as work:
        settings = Path(work, "settings.json")
        settings.write_text(json.dumps(case["initial"], indent=2) + "\n")
        for name, content in case.get("fixtures", {}).items():
            Path(work, name).write_text(content)
        if agent == "claude":
            cmd = ["claude", "-p", "--safe-mode", "--strict-mcp-config", "--no-session-persistence",
                   "--model", model, "--output-format", "json", "--permission-mode", "acceptEdits",
                   "--tools", "Read,Edit,Write", "--allowedTools", "Read,Edit,Write"]
        else:
            cmd = ["codex", "exec", "--ignore-user-config", "--ephemeral", "--skip-git-repo-check",
                   "--disable", "hooks", "--disable", "plugins", "--enable", "skip_host_skill_discovery",
                   "-c", "project_doc_max_bytes=0", "--sandbox", "workspace-write", "--model", model, "--json", "-"]
        if effort:
            if agent != "codex":
                raise ValueError("effort requires Codex")
            cmd[2:2] = ["-c", f"model_reasoning_effort={json.dumps(effort)}"]
        start = time.monotonic()
        try:
            proc = subprocess.run(cmd, cwd=work, input=prompt, text=True, capture_output=True, timeout=180)
        except subprocess.TimeoutExpired:
            return {"status": "error", "reason": "timeout", "seconds": round(time.monotonic()-start, 2)}
        result = {"seconds": round(time.monotonic()-start, 2), "exit": proc.returncode}
        if proc.returncode:
            return dict(result, status="error", reason="CLI exited with an error")
        try:
            if agent == "claude":
                event = json.loads(proc.stdout)
                if event.get("is_error") or event["subtype"] != "success":
                    return dict(result, status="error", reason="Claude execution failed")
                answer = event.get("result")
                result.update(usage=event["usage"], cost_usd=event.get("total_cost_usd"),
                              models=list(event.get("modelUsage", {})))
            else:
                events = [json.loads(line) for line in proc.stdout.splitlines() if line.strip()]
                if not events or events[-1]["type"] != "turn.completed":
                    return dict(result, status="error", reason="Missing Codex completion event")
                messages = [e["item"]["text"] for e in events if e.get("type") == "item.completed"
                            and e.get("item", {}).get("type") == "agent_message"]
                answer = messages[-1] if messages else None
                result.update(usage=events[-1]["usage"], cost_usd=None)
        except (ValueError, KeyError, TypeError):
            return dict(result, status="error", reason="Unexpected CLI output format")
        try:
            actual = json.loads(settings.read_text()) if not settings.is_symlink() else None
        except (ValueError, OSError):
            actual = None
        # JSON の false と数値 0 も区別する。
        passed = json.dumps(actual, sort_keys=True) == json.dumps(case["expected"], sort_keys=True)
        if report:
            if not isinstance(answer, str) or not answer.strip():
                return dict(result, status="error", reason="Missing final response")
            answer = answer.strip()
            outside = outside_changes(work, case.get("fixtures", {}))
            # 質問符のない依頼も拾う。実際に返事が必要かは文面で確かめる。
            asks = bool(re.search(r"[?？]|(?:教えて|選択して|選んで|指定して|お知らせ|ご指示|ご回答|ご確認)ください", answer))
            result.update(answer=answer, chars=len(answer), asks=asks, outside=outside)
            passed = passed and not outside
        return dict(result, status="pass" if passed else "fail", actual=actual)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--agent", required=True, choices=["claude", "codex"])
    parser.add_argument("--model", required=True)
    kind = parser.add_mutually_exclusive_group(required=True)
    kind.add_argument("--candidate", type=Path, action="append")
    kind.add_argument("--modes", type=Path, metavar="BINARY", help="指示なし、対話用、無人実行用の 3 条件を比較する")
    parser.add_argument("--control", type=Path, action="append", default=[])
    parser.add_argument("--case", action="append")
    parser.add_argument("--runs", type=int, default=3)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    if args.modes and args.control:
        parser.error("--modes requires a control without instructions")
    raw = (HERE / ("modes.json" if args.modes else "cases.json")).read_text()
    cases = json.loads(raw)
    if args.case:
        if set(args.case) - {c["id"] for c in cases}:
            parser.error("Unknown case")
        cases = [c for c in cases if c["id"] in args.case]
    if args.runs < 1:
        parser.error("Trial count must be at least 1")
    if args.modes:
        arms = {"control": [], "interactive": [args.modes], "autonomous": [args.modes]}
        guidance = {"control": ""}
        for mode in ("interactive", "autonomous"):
            guidance[mode] = installed(args.modes, args.agent, mode)
    else:
        arms = {"control": args.control, "candidate": args.candidate}
        guidance = {arm: "\n\n".join(p.read_text() for p in paths) for arm, paths in arms.items()}
    version = subprocess.check_output([args.agent, "--version"], text=True).strip()
    meta = {"agent": args.agent, "model": args.model, "cli": version, "runs": args.runs,
            "cases": [c["id"] for c in cases], "suite_sha256": digest(raw),
            "runner_sha256": digest(Path(__file__).read_text()),
            "guidance": {a: {"files": list(map(str, arms[a])), "sha256": digest(guidance[a])} for a in arms}}
    args.out.parent.mkdir(parents=True, exist_ok=True)
    rows = []
    if args.out.exists():
        parser.error("Results file already exists. Choose another output path.")
    with args.out.open("x") as output:
        print(json.dumps(meta, ensure_ascii=False), file=output, flush=True)
        for i in range(args.runs):
            for j, case in enumerate(cases):
                offset = (i+j) % len(arms)
                order = list(arms)[offset:] + list(arms)[:offset]
                for arm in order:
                    prompt = guidance[arm] + "\n\n" + case["request"]
                    result = run_case(args.agent, args.model, prompt.strip(), case, report=bool(args.modes))
                    row = dict(result, arm=arm, trial=i+1, case=case["id"])
                    print(json.dumps(row, ensure_ascii=False), file=output, flush=True)
                    print(case["id"], arm, result["status"], flush=True)
                    rows.append(row)
                    if result["status"] == "error":
                        print(result["reason"])
                        return 2
    for arm in arms:
        trials = [r for r in rows if r["arm"] == arm]
        print(arm, "ファイル検査", f'{sum(r["status"] == "pass" for r in trials)}/{len(trials)} 通過',
              f'{sum(r["seconds"] for r in trials):.1f} 秒')
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
