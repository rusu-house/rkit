"""Exercise upgrades across three public builds without touching any user installation."""
from argparse import ArgumentParser
from itertools import product
from pathlib import Path
import json
import subprocess
from tempfile import TemporaryDirectory

REVIEW = "workflows/review-verify.js"
WORKFLOWS = (REVIEW, "workflows/onboarding.js")


def prepare(home, original):
    (home/".claude/workflows").mkdir(parents=True)
    originals = {name: (f"original {name}\n".encode() if original else None) for name in WORKFLOWS}
    for name, data in originals.items():
        if data is not None:
            (home/".claude"/name).write_bytes(data)
    return originals


def snapshot(home):
    return {name: (home/".claude"/name).read_bytes() for name in WORKFLOWS}


def run(home, binary, agent, operation="setup"):
    env = {"HOME": str(home), "PATH": "/usr/bin:/bin",
           "CODEX_HOME": str(home/".codex"), "CLAUDE_CONFIG_DIR": str(home/".claude"),
           "RKIT_ROOT": str(home/".local/share/rkit"), "RKIT_STATE_DIR": str(home/"state")}
    result = subprocess.run([binary, operation, "--agent", agent], cwd=home, env=env,
                            capture_output=True, check=True, timeout=90)
    return result.stderr


def retained(home, expected, originals):
    if snapshot(home) != expected:
        raise ValueError("unexpected workflow contents")
    if expected != originals:
        record = json.loads((home/".claude/.rkit-file-baseline.json").read_text())
        for name, data in originals.items():
            if record[name] != (list(data) if data is not None else None):
                raise ValueError(f"lost pre-installation contents for {name}")
    share = home/".local/share/rkit"
    if (share/"shared/skills/ui/SKILL.md").exists() or any((share/"claude"/w).exists() for w in WORKFLOWS):
        raise ValueError("retired assets remained in the plugin directory")


def check(older, before, after, original, edited, order):
    with TemporaryDirectory() as directory:
        home = Path(directory).resolve()
        source = home/".local/share/rkit/claude"/REVIEW
        originals = prepare(home, original)
        run(home, older, "claude")
        installed = snapshot(home)
        run(home, before, "codex")
        if snapshot(home) != installed or (installed[REVIEW] == source.read_bytes()) != (older == before):
            raise ValueError("unexpected source versions")
        if edited:
            for name in WORKFLOWS:
                (home/".claude"/name).write_text(f"edited {name}\n")
        expected = snapshot(home)
        for iteration in range(2):
            warnings = b"".join(run(home, after, agent) for agent in order)
            if iteration == 0 and any(f"Kept {w} ".encode() not in warnings for w in WORKFLOWS):
                raise ValueError("no notice for a retained file")
            retained(home, expected, originals)


def edge_case(older, before, after, case, original=True):
    with TemporaryDirectory() as directory:
        home = Path(directory).resolve()
        originals = prepare(home, original)
        active = home/".claude"/REVIEW
        if case in ("manual-rollback", "source-collision"):
            run(home, older, "codex")
            source = home/".local/share/rkit/claude"/REVIEW
            version = source.read_bytes()
            run(home, before, "claude")
            if version == active.read_bytes():
                raise ValueError("need two different workflow versions")
            active.write_bytes(version)
            expected = snapshot(home)
            if case == "source-collision":
                run(home, older, "codex")
                if source.read_bytes() != version:
                    raise ValueError("expected a shared source matching the edit")
            run(home, after, "claude")
            retained(home, expected, originals)
            return
        if case == "older-uninstall":
            run(home, older, "all")
            run(home, after, "codex")
            run(home, older, "claude", "uninstall")
            run(home, after, "all")
            expected = originals
        else:
            run(home, older, "claude")
            expected = snapshot(home)
            run(home, after, "claude", "uninstall")
            run(home, after, "claude")
        retained(home, expected, originals)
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
