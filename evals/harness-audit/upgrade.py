"""Exercise upgrades across three public builds without touching any user installation."""
from argparse import ArgumentParser
from itertools import product
from pathlib import Path
import json
import subprocess
from tempfile import TemporaryDirectory


def run(home, binary, agent, operation="setup"):
    env = {"HOME": str(home), "PATH": "/usr/bin:/bin",
           "CODEX_HOME": str(home/".codex"), "CLAUDE_CONFIG_DIR": str(home/".claude"),
           "RKIT_ROOT": str(home/".local/share/rkit"), "RKIT_STATE_DIR": str(home/"state")}
    result = subprocess.run([binary, operation, "--agent", agent], cwd=home, env=env,
                            capture_output=True, check=True, timeout=90)
    return result.stderr


def retained(home, active, expected, original):
    observed = active.read_bytes() if active.exists() else None
    if observed != expected:
        raise ValueError("unexpected workflow contents")
    if expected is not None and expected != b"original\n":
        record = json.loads((home/".claude/.rkit-file-baseline.json").read_text())
        before = record["workflows/review-verify.js"]
        if (bytes(before) if before is not None else None) != (b"original\n" if original else None):
            raise ValueError("lost pre-installation contents")
    share = home/".local/share/rkit"
    if any((share/name).exists() for name in ("shared/skills/ui/SKILL.md",
                                              "claude/workflows/review-verify.js")):
        raise ValueError("retired assets remained in the plugin directory")


def check(older, before, after, original, edited, order):
    with TemporaryDirectory() as directory:
        home = Path(directory).resolve()
        source = home/".local/share/rkit/claude/workflows/review-verify.js"
        active = home/".claude/workflows/review-verify.js"
        if original:
            active.parent.mkdir(parents=True)
            active.write_text("original\n")
        run(home, older, "claude")
        installed = active.read_bytes()
        run(home, before, "codex")
        if active.read_bytes() != installed or (installed == source.read_bytes()) != (older == before):
            raise ValueError("unexpected source versions")
        if edited:
            active.write_text("edited\n")
        expected = active.read_bytes()
        for iteration in range(2):
            warnings = b"".join(run(home, after, agent) for agent in order)
            if iteration == 0 and b"Kept workflows/review-verify.js" not in warnings:
                raise ValueError("no notice for a retained file")
            retained(home, active, expected, original)


def edge_case(older, before, after, case, original=True):
    with TemporaryDirectory() as directory:
        home = Path(directory).resolve()
        active = home/".claude/workflows/review-verify.js"
        active.parent.mkdir(parents=True)
        if original:
            active.write_bytes(b"original\n")
        if case in ("manual-rollback", "source-collision"):
            run(home, older, "codex")
            source = home/".local/share/rkit/claude/workflows/review-verify.js"
            version = source.read_bytes()
            run(home, before, "claude")
            if version == active.read_bytes():
                raise ValueError("need two different workflow versions")
            active.write_bytes(version)
            if case == "source-collision":
                run(home, older, "codex")
                if source.read_bytes() != version:
                    raise ValueError("expected a shared source matching the edit")
            run(home, after, "claude")
            retained(home, active, version, original)
            return
        if case == "older-uninstall":
            run(home, older, "all")
            run(home, after, "codex")
            run(home, older, "claude", "uninstall")
            run(home, after, "all")
            expected = b"original\n"
        else:
            run(home, older, "claude")
            expected = active.read_bytes()
            run(home, after, "claude", "uninstall")
            run(home, after, "claude")
        retained(home, active, expected, True)
        if (home/".local/share/rkit/pending-retirements.json").exists():
            raise ValueError("unexpected pending retirement")


if __name__ == "__main__":
    p = ArgumentParser(description=__doc__)
    for flag in ("older", "before", "after"):
        p.add_argument("--"+flag, type=lambda x: Path(x).resolve(), required=True)
    args = p.parse_args()
    orders = [("claude", "codex"), ("codex", "claude"), ("all",)]
    for version, original, edited, order in product((args.before, args.older), (False, True), (False, True), orders):
        check(version, args.before, args.after, original, edited, order)
        print("passed", "same" if version == args.before else "mixed", original, edited, "+".join(order), flush=True)
    for case, original in product(("manual-rollback", "source-collision"), (False, True)):
        edge_case(args.older, args.before, args.after, case, original)
        print("passed", case, original, flush=True)
    for version, case in product((args.before, args.older), ("older-uninstall", "reinstall")):
        edge_case(version, args.before, args.after, case)
        print("passed", "recent" if version == args.before else "older", case, flush=True)
