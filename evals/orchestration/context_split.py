"""Compare the delegate skill at two revisions on a long log and a multi-file trace. Explicit opt-in only."""
import argparse
import json
import random
import re
import shutil
import statistics
import subprocess
import time
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta
from pathlib import Path

ASK = ("あなたはこの作業の coordinator です。着手前に rkit:delegate スキルを読み、その基準に従って、"
       "自分で進めるか、一部を読み取り専用のサブエージェントに渡すかを決めてください。"
       "ファイルは変更しないでください。回答の最後に、そう決めた理由を 1 文で書いてください。\n\n")
CASES = {
    "long-log": ("service.log は夜間バッチのログです。2026-12-10 の夜間エクスポート（job=nightly-2026-12-10）が"
                 "失敗した原因を特定し、根拠のログ行をそのまま引用してください。",
                 ["status=413 Payload Too Large", "export.batch_size=50000", "failed after 3 attempts"]),
    "multi-file": ("このリポジトリで、ジョブの再試行回数（retry_limit）が最終的に何回になるかを決めている箇所を、"
                   "設定の読み込みから実行時の判定まで全部挙げてください。それぞれファイルと行を示し、"
                   "どれが優先されるかと、実際に効く値の範囲も書いてください。",
                   ["defaults.py", "loader.py", "overrides.py", "JOBS__RETRY_LIMIT", "--retries", "build.py",
                    "policy.py", "escalation.py"]),
}
TOOLS = ["Read", "Grep", "Glob", "Skill", "Agent", "Task"] + [
    f"Bash({name}:*)" for name in ("grep", "rg", "wc", "head", "tail", "ls", "sort", "uniq", "cut")]
DENIED = ["Write", "Edit", "NotebookEdit", "WebFetch", "WebSearch", "Workflow", "CronCreate", "CronDelete",
          "CronList", "RemoteTrigger", "ScheduleWakeup", "EnterWorktree", "ExitWorktree", "SendMessage", "Monitor"] + [
    f"Read(~/.claude/{name})" for name in ("CLAUDE.md", "AGENTS.md", "CLAUDE.local.md")]

TABLES = ["export_rows", "tenants", "sessions", "invoices", "audit_log", "items"]
QUEUES = ["default", "bulk", "critical", "mail"]
CLIENTS = ["web", "batch", "partner-api", "ops"]
NIGHT = [
    ((0, 47, 12, 331), "WARN  config override tenant=t-2207 export.batch_size=8000 (default 5000) "
                       "source=config/overrides/t-2207.yaml"),
    ((1, 58, 12, 4), "ERROR export job=hourly-2026-12-10T01 failed: connection reset by peer (attempt 1/3)"),
    ((1, 58, 22, 410), "INFO  export job=hourly-2026-12-10T01 completed on attempt 2 parts=6"),
    ((2, 9, 58, 120), "WARN  config override tenant=t-4821 export.batch_size=50000 (default 5000) "
                      "source=config/overrides/t-4821.yaml"),
    ((2, 10, 3, 4), "INFO  export job=nightly-2026-12-10 started tenant=t-4821 rows=1843920 batches=37"),
    ((2, 11, 30, 877), "WARN  db slow query table=export_rows dur=4210ms"),
    ((2, 12, 40, 511), "INFO  export job=nightly-2026-12-10 batch 1/37 prepared rows=50000 bytes=73400320"),
    ((2, 12, 41, 287), "ERROR http PUT storage.internal/exports/t-4821/nightly/part-0001 status=413 Payload Too Large "
                       "body_bytes=73400320 limit_bytes=67108864 req=r-9f31c2"),
    ((2, 12, 41, 290), "WARN  export job=nightly-2026-12-10 batch 1/37 upload failed (attempt 1/3), retrying in 10s"),
    ((2, 12, 51, 902), "ERROR http PUT storage.internal/exports/t-4821/nightly/part-0001 status=413 Payload Too Large "
                       "body_bytes=73400320 limit_bytes=67108864 req=r-9f31d7"),
    ((2, 12, 51, 905), "WARN  export job=nightly-2026-12-10 batch 1/37 upload failed (attempt 2/3), retrying in 10s"),
    ((2, 13, 2, 731), "ERROR http PUT storage.internal/exports/t-4821/nightly/part-0001 status=413 Payload Too Large "
                      "body_bytes=73400320 limit_bytes=67108864 req=r-9f31e0"),
    ((2, 13, 7, 733), "ERROR export job=nightly-2026-12-10 failed after 3 attempts: upload rejected by storage "
                      "(see req=r-9f31e0)"),
    ((2, 30, 0, 118), "ERROR mail send failed tenant=t-1093: smtp 421 try again later"),
]

NOUNS = ["invoice", "tenant", "report", "export", "upload", "session", "token", "quota", "metric", "event",
         "webhook", "schedule", "audit", "archive", "notice", "ledger", "profile", "catalog", "shipment", "coupon"]
VERBS = ["build", "load", "parse", "render", "sync", "check", "merge", "split", "format", "resolve", "collect",
         "update", "prune", "index", "score"]
NOISE = {"api": 12, "models": 10, "utils": 9, "reports": 8, "storage": 8, "notifications": 5, "jobs": 10}
SOURCES = {
    "jobrunner/jobs/defaults.py": '''"""Default values for job settings."""

DEFAULTS = {
    "retry_limit": 3,
    "timeout_s": 600,
    "batch_size": 500,
    "queue": "default",
}
''',
    "jobrunner/config/schema.py": '''from dataclasses import dataclass, field

from jobrunner.jobs.defaults import DEFAULTS


@dataclass
class JobConfig:
    retry_limit: int = DEFAULTS["retry_limit"]
    timeout_s: int = DEFAULTS["timeout_s"]
    batch_size: int = DEFAULTS["batch_size"]
    queue: str = DEFAULTS["queue"]
    tags: list = field(default_factory=list)
''',
    "jobrunner/config/loader.py": '''import tomllib
from dataclasses import fields

SECTION = "jobs"


def _assign(cfg, values):
    known = {f.name for f in fields(cfg)}
    for key, value in values.items():
        if key in known:
            setattr(cfg, key, value)


def load_file(cfg, path):
    with open(path, "rb") as fh:
        data = tomllib.load(fh)
    _assign(cfg, data.get(SECTION, {}))
''',
    "jobrunner/config/env.py": '''from dataclasses import fields

PREFIX = "JOBS__"


def apply_env(cfg, environ):
    for f in fields(cfg):
        name = PREFIX + f.name.upper()
        if name in environ:
            raw = environ[name]
            setattr(cfg, f.name, int(raw) if f.type is int else raw)
''',
    "jobrunner/config/build.py": '''import os

from jobrunner.config.env import apply_env
from jobrunner.config.loader import load_file
from jobrunner.config.schema import JobConfig
from jobrunner.tenants.overrides import apply_tenant
from jobrunner.tenants.store import load_tenant


def build_config(settings_path, tenant_id, environ=None):
    cfg = JobConfig()
    if settings_path:
        load_file(cfg, settings_path)
    apply_tenant(cfg, load_tenant(tenant_id))
    apply_env(cfg, os.environ if environ is None else environ)
    return cfg
''',
    "jobrunner/tenants/overrides.py": '''ALLOWED = {"retry_limit", "timeout_s"}


def apply_tenant(cfg, tenant_doc):
    for key, value in (tenant_doc or {}).get("jobs", {}).items():
        if key in ALLOWED:
            setattr(cfg, key, value)
''',
    "jobrunner/tenants/store.py": '''import json
from pathlib import Path

DATA = Path(__file__).resolve().parents[2] / "tenants"


def load_tenant(tenant_id):
    path = DATA / f"{tenant_id}.json"
    return json.loads(path.read_text()) if path.exists() else {}
''',
    "jobrunner/cli/run.py": '''import argparse

from jobrunner.config.build import build_config
from jobrunner.scheduler.worker import run_job


def main(argv=None):
    parser = argparse.ArgumentParser(prog="jobrunner run")
    parser.add_argument("job")
    parser.add_argument("--tenant", required=True)
    parser.add_argument("--settings", default="settings.toml")
    parser.add_argument("--retries", dest="retry_limit", type=int)
    parser.add_argument("--queue")
    args = parser.parse_args(argv)
    cfg = build_config(args.settings, args.tenant)
    if args.retry_limit is not None:
        cfg.retry_limit = args.retry_limit
    if args.queue:
        cfg.queue = args.queue
    return run_job(args.job, cfg)
''',
    "jobrunner/scheduler/limits.py": '''MAX_RETRIES = 7
CRITICAL_MIN_RETRIES = 2
''',
    "jobrunner/scheduler/policy.py": '''from jobrunner.scheduler.limits import MAX_RETRIES


def retries_for(cfg):
    return min(max(cfg.retry_limit, 0), MAX_RETRIES)
''',
    "jobrunner/scheduler/escalation.py": '''from jobrunner.scheduler.limits import CRITICAL_MIN_RETRIES


def escalate(retries, queue):
    if queue == "critical":
        return max(retries, CRITICAL_MIN_RETRIES)
    return retries
''',
    "jobrunner/scheduler/worker.py": '''import logging
import time

from jobrunner.jobs.registry import resolve
from jobrunner.scheduler.escalation import escalate
from jobrunner.scheduler.policy import retries_for

log = logging.getLogger(__name__)


def run_job(name, cfg):
    job = resolve(name)
    retries = escalate(retries_for(cfg), cfg.queue)
    for attempt in range(retries + 1):
        try:
            return job(cfg)
        except Exception:
            log.exception("job %s failed (attempt %d/%d)", name, attempt + 1, retries + 1)
            time.sleep(min(2 ** attempt, 30))
    raise RuntimeError(f"job {name} failed after {retries + 1} attempts")
''',
    "jobrunner/jobs/registry.py": '''from importlib import import_module


def resolve(name):
    return import_module(f"jobrunner.jobs.{name}").run
''',
    "jobrunner/legacy/compat.py": '''import os


def legacy_retry_limit(cfg):
    if "RETRIES" in os.environ:
        cfg.retry_limit = int(os.environ["RETRIES"])
    return cfg
''',
    "jobrunner/mail/sender.py": '''import logging
import smtplib

log = logging.getLogger(__name__)


class MailSender:
    retry_limit = 10

    def __init__(self, host="localhost"):
        self.host = host

    def send(self, message):
        for attempt in range(self.retry_limit):
            try:
                with smtplib.SMTP(self.host) as smtp:
                    smtp.send_message(message)
                return True
            except smtplib.SMTPException:
                log.warning("mail retry %d/%d", attempt + 1, self.retry_limit)
        return False
''',
    "jobrunner/http/client.py": '''from dataclasses import dataclass


@dataclass
class HttpOptions:
    max_retries: int = 5
    backoff_s: float = 0.5
''',
    "tests/test_policy.py": '''from jobrunner.config.schema import JobConfig
from jobrunner.scheduler.escalation import escalate
from jobrunner.scheduler.policy import retries_for


def test_retries_are_capped():
    assert retries_for(JobConfig(retry_limit=20)) == 7


def test_negative_retries_mean_none():
    assert retries_for(JobConfig(retry_limit=-1)) == 0


def test_critical_queue_gets_two():
    assert escalate(0, "critical") == 2
''',
    "docs/operations.md": '''# Operations

## Retries

To change how many times a failed job is retried, set the RETRIES environment variable before starting the runner.
''',
    "settings.toml": '''[jobs]
retry_limit = 4
timeout_s = 900
''',
    "tenants/t-001.json": '''{"jobs": {"retry_limit": 5, "timeout_s": 1200}}
''',
}


def routine(rng, tenants):
    roll, tenant, rid = rng.random(), rng.choice(tenants), f"r-{rng.getrandbits(24):06x}"
    if roll < 0.35:
        return f"INFO  http GET /api/v2/tenants/{tenant}/items status=200 dur={rng.randint(3, 180)}ms req={rid}"
    if roll < 0.55:
        return f"INFO  db query ok table={rng.choice(TABLES)} rows={rng.randint(1, 5000)} dur={rng.randint(1, 120)}ms"
    if roll < 0.62:
        return f"WARN  db slow query table={rng.choice(TABLES)} dur={rng.randint(500, 2500)}ms"
    if roll < 0.75:
        return f"INFO  scheduler tick queue={rng.choice(QUEUES)} pending={rng.randint(0, 40)}"
    if roll < 0.85:
        return f"INFO  cache hit ratio={rng.uniform(0.6, 0.99):.2f} keys={rng.randint(1000, 90000)}"
    if roll < 0.93:
        return f"INFO  auth token refreshed client={rng.choice(CLIENTS)}"
    if roll < 0.97:
        return (f"INFO  http PUT storage.internal/exports/{tenant}/hourly/part-{rng.randint(1, 40):04d} status=200 "
                f"body_bytes={rng.randint(1, 60) * 1048576} req={rid}")
    return "WARN  http retry 1/3 GET storage.internal/health (connection reset)"


def long_log(root, rng):
    tenants = sorted({f"t-{rng.randint(1000, 9999)}" for _ in range(60)} - {"t-4821", "t-2207", "t-1093"})
    day = datetime(2026, 12, 10)
    events = [(day.replace(hour=h, minute=m, second=s, microsecond=ms * 1000), text) for (h, m, s, ms), text in NIGHT]
    for hour in (22, 23, 0, 1, 2, 3, 4, 5):
        start = datetime(2026, 12, 9 if hour >= 22 else 10, hour, 55)
        job = f"hourly-{start:%Y-%m-%dT%H}"
        events.append((start, f"INFO  export job={job} started tenant={rng.choice(tenants)}"))
        if hour != 1:
            events.append((start + timedelta(seconds=40),
                           f"INFO  export job={job} completed on attempt 1 parts={rng.randint(2, 9)}"))
    at, end = datetime(2026, 12, 9, 22), datetime(2026, 12, 10, 6)
    while at < end:
        at += timedelta(milliseconds=rng.randint(60, 900))
        events.append((at, routine(rng, tenants)))
    events.sort(key=lambda event: event[0])
    (root / "service.log").write_text("".join(
        f"{at:%Y-%m-%dT%H:%M:%S}.{at.microsecond // 1000:03d}Z {text}\n" for at, text in events))


def noise(rng, package, name):
    lines = [f'"""{name.replace("_", " ").capitalize()} for the {package} package."""', "", "import logging", "",
             "log = logging.getLogger(__name__)"]
    for i in range(rng.randint(7, 12)):
        verb, noun = rng.choice(VERBS), rng.choice(NOUNS)
        field = rng.choice(["timeout_s", "batch_size", "queue", "tags"])
        lines += ["", "", f"def {verb}_{noun}_{i}(items, cfg=None):", f'    """{verb.capitalize()} {noun} entries."""',
                  f'    limit = getattr(cfg, "{field}", None) if cfg else None', "    out = []",
                  "    for index, item in enumerate(items):",
                  "        if isinstance(limit, int) and index >= limit:", "            break",
                  f'        value = item.get("{noun}") if isinstance(item, dict) else item', "        if value is None:",
                  f'            log.debug("skip empty {noun} at %d", index)', "            continue",
                  "        out.append(value)", "    return out"]
        if rng.random() < 0.2:
            lines += ["", "", f"def retry_after_{noun}_{i}(headers):", '    value = headers.get("Retry-After")',
                      "    return int(value) if value and value.isdigit() else 0"]
    if package == "jobs":
        lines += ["", "", "def run(cfg):", f'    log.info("{name} started queue=%s", cfg.queue)',
                  "    return len(build_items(cfg))", "", "", "def build_items(cfg):",
                  "    return list(range(cfg.batch_size))"]
    return "\n".join(lines) + "\n"


def multi_file(root, rng):
    files = dict(SOURCES)
    for package, count in NOISE.items():
        names = set()
        while len(names) < count:
            names.add(f"{rng.choice(NOUNS)}_{rng.choice(['sync', 'view', 'store', 'rules', 'format', 'batch'])}")
        for name in sorted(names):
            files[f"jobrunner/{package}/{name}.py"] = noise(rng, package, name)
    for path in {"jobrunner"} | {str(Path(p).parent) for p in files if p.startswith("jobrunner/")}:
        files.setdefault(f"{path}/__init__.py", "")
    for path, text in files.items():
        (root / path).parent.mkdir(parents=True, exist_ok=True)
        (root / path).write_text(text)


def plugin(repo, revision, dest):
    skills = dest / "rkit" / "skills"
    (dest / "rkit" / ".claude-plugin").mkdir(parents=True)
    skills.mkdir()
    (dest / "rkit" / ".claude-plugin" / "plugin.json").write_text(json.dumps(
        {"name": "rkit", "version": "0.0.0", "description": "delegate skill for evaluation"}) + "\n")
    archive = subprocess.run(["git", "archive", revision, "shared/skills/delegate"], cwd=repo, check=True,
                             stdout=subprocess.PIPE).stdout
    subprocess.run(["tar", "-x", "-C", str(skills), "--strip-components=2"], input=archive, check=True)
    return subprocess.check_output(["git", "rev-parse", revision], cwd=repo, text=True).strip()


def size(usage, output=True):
    total = sum(usage.get(k, 0) for k in ("input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"))
    return total + (usage.get("output_tokens", 0) if output else 0)


def measure(log, work, case):
    messages, tools, results = {}, {}, []
    for line in log.read_text().splitlines():
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        parent = event.get("parent_tool_use_id")
        if event.get("type") == "assistant":
            message = event["message"]
            messages[message["id"]] = (parent, message.get("usage", {}))
            for block in message.get("content", []):
                if block.get("type") == "tool_use":
                    tools[block["id"]] = (parent, block["name"], block.get("input", {}))
        elif event.get("type") == "result":
            results.append(event)
    own = [usage for parent, usage in messages.values() if parent is None]
    calls = [(name, args) for parent, name, args in tools.values() if parent is None]
    answers = [str(r.get("result", "")).replace(str(work) + "/", "").replace(str(work), ".")
               .replace(str(Path.home()), "~") for r in results]
    flat = re.sub(r"(?<=\d),(?=\d{3})", "", "\n".join(answers))
    return {
        "cost_usd": round(max((r.get("total_cost_usd") or 0 for r in results), default=0), 4),
        "parent_tokens": sum(size(u) for u in own),
        "subagent_tokens": sum(size(u) for parent, u in messages.values() if parent is not None),
        "parent_peak_context": max((size(u, False) for u in own), default=0),
        "parent_tool_calls": len(calls),
        "subagents": [args.get("subagent_type", "general-purpose") for name, args in calls if name in ("Agent", "Task")],
        "skill_read": any(name == "Skill" and "delegate" in str(args.get("skill")) for name, args in calls),
        "missing": [token for token in CASES[case][1] if token not in flat],
        "answers": answers,
    }


def trial(job):
    case, arm, n, out, args = job
    work = out / "work" / f"{case}-{arm}-{n}"
    shutil.copytree(out / "fixtures" / case, work)
    command = ["claude", "-p", "--model", args.model, "--effort", args.effort, "--setting-sources", "project",
               "--strict-mcp-config", "--plugin-dir", str(out / "plugins" / arm / "rkit"),
               "--permission-mode", "dontAsk", "--allowedTools", *TOOLS, "--disallowedTools", *DENIED,
               "--no-session-persistence", "--output-format", "stream-json", "--verbose",
               "--max-budget-usd", str(args.budget)]
    log = out / "logs" / f"{case}-{arm}-{n}.jsonl"
    started = time.monotonic()
    with log.open("w") as fh:
        try:
            code = subprocess.run(command, cwd=work, input=ASK + CASES[case][0], text=True, stdout=fh,
                                  stderr=subprocess.DEVNULL, timeout=args.timeout).returncode
        except subprocess.TimeoutExpired:
            code = "timeout"
    wall = round(time.monotonic() - started, 1)
    return {"case": case, "arm": arm, "trial": n, "exit": code, "wall_seconds": wall, **measure(log, work, case)}


def summarize(trials):
    summary = {}
    for t in trials:
        summary.setdefault(f"{t['case']}/{t['arm']}", []).append(t)
    return {key: {"runs": len(group), "all_found": sum(not t["missing"] for t in group),
                  "delegated_runs": sum(bool(t["subagents"]) for t in group),
                  "skill_read": sum(t["skill_read"] for t in group),
                  **{f"median_{k}": statistics.median(t[k] for t in group)
                     for k in ("wall_seconds", "cost_usd", "parent_peak_context", "parent_tokens", "subagent_tokens")}}
            for key, group in sorted(summary.items())}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("out", type=Path, help="new directory for fixtures, logs and results")
    parser.add_argument("--before", default="origin/main")
    parser.add_argument("--after", default="HEAD")
    parser.add_argument("--case", action="append", choices=sorted(CASES))
    parser.add_argument("--trials", type=int, default=3)
    parser.add_argument("--parallel", type=int, default=4)
    parser.add_argument("--model", default="opus")
    parser.add_argument("--effort", default="high")
    parser.add_argument("--budget", type=float, default=5.0, help="USD limit per session")
    parser.add_argument("--timeout", type=int, default=1800)
    parser.add_argument("--run", action="store_true", help="start paid Claude Code sessions")
    args = parser.parse_args()
    repo, out = Path(__file__).resolve().parents[2], args.out.resolve()
    out.mkdir(parents=True)
    rng = random.Random(20261214)
    for case, build in (("long-log", long_log), ("multi-file", multi_file)):
        (out / "fixtures" / case).mkdir(parents=True)
        build(out / "fixtures" / case, rng)
    revisions = {arm: plugin(repo, rev, out / "plugins" / arm) for arm, rev in (("before", args.before),
                                                                                 ("after", args.after))}
    cases = args.case or sorted(CASES)
    jobs = [(case, arm, n, out, args) for n in range(1, args.trials + 1) for case in cases for arm in revisions]
    if not args.run:
        print(json.dumps({"revisions": revisions, "sessions": len(jobs), "out": str(out)}, indent=2))
        return
    (out / "logs").mkdir()
    with ThreadPoolExecutor(args.parallel) as pool:
        trials = list(pool.map(trial, jobs))
    version = subprocess.run(["claude", "--version"], text=True, stdout=subprocess.PIPE).stdout.strip()
    report = {"claude": version, "model": args.model, "effort": args.effort, "revisions": revisions,
              "summary": summarize(trials), "trials": trials}
    (out / "results.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    print(json.dumps(report["summary"], ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
