"""Move an existing installation before running rkit setup. Dry run by default."""
import argparse
import os
from pathlib import Path


def directory(key, default):
    path = Path(os.environ.get(key) or default)
    if not path.is_absolute():
        raise SystemExit(f"Expected an absolute path for {key}")
    return path


def plan():
    home = Path.home()
    state = directory("XDG_STATE_HOME", home / ".local/state")
    share = directory("XDG_DATA_HOME", home / ".local/share")
    config = directory("XDG_CONFIG_HOME", home / ".config")
    codex = directory("CODEX_HOME", home / ".codex")
    claude = directory("CLAUDE_HOME", os.environ.get("CLAUDE_CONFIG_DIR") or home / ".claude")
    skills = directory("RKIT_SKILLS_DIR", home / ".agents/skills")
    moves = []
    for parent, name, link in [
        (state, "ai-harness", True),
        (share, "ai-harness", True),
        (config, "ai-harness", False),
        (codex, "ai-harness", False),
        (skills.parent, "ai-harness-skill-backups", False),
        (claude, ".ai-harness-file-baseline.json", False),
        (claude, ".ai-harness-settings-baseline.json", False),
    ]:
        src = parent.resolve() / name
        dst = src.with_name(name.replace("ai-harness", "rkit"))
        if src.is_symlink():
            if link and os.readlink(src) == dst.name and not dst.is_symlink() and dst.is_dir():
                continue
            raise SystemExit(f"Unexpected symlink: {src}")
        if not src.exists():
            continue
        if not (src.is_file() if name.endswith(".json") else src.is_dir()):
            raise SystemExit(f"Unexpected file type: {src}")
        if os.path.lexists(dst):
            raise SystemExit(f"Destination already exists: {dst}")
        if (src, dst, link) not in moves:
            moves.append((src, dst, link))
    return moves


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apply", action="store_true")
    args = parser.parse_args()
    moves = plan()
    for src, dst, link in moves:
        print(f"{src} -> {dst}" + (" (keep compatibility link)" if link else ""))
    if not args.apply:
        return
    # Old reports include absolute paths. Keep them readable without copying
    # or rewriting evidence. The old local plugin may still point at share.
    for src, dst, link in moves:
        if os.path.lexists(dst):
            raise SystemExit(f"Destination already exists: {dst}")
        src.rename(dst)
        if link:
            try:
                src.symlink_to(dst.name, target_is_directory=True)
            except OSError:
                if not os.path.lexists(src):
                    dst.rename(src)
                raise


if __name__ == "__main__":
    main()
