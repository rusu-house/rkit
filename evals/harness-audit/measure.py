"""配布物を一時環境で比較し、短い調査の既存記録を方式ごとに再集計する。"""
from collections import defaultdict
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]


def install(binary, agent, mode, targets=()):
    with TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        args = [binary, "install", "--agent", agent]
        if mode:
            guide, skills = home / "guide.md", home / "skills"
            args += ["--mode", mode, "--instructions", guide, "--skills", skills]
            for path in targets:
                args += ["--target", path]
        else:
            guide = home / f".{agent}" / "AGENTS.md"
            skills = home / (".agents/skills" if agent == "codex" else ".local/share/ai-harness/shared/skills")
        subprocess.run(args, cwd=home, env={"HOME": str(home), "PATH": "/usr/bin:/bin"},
                       stdout=subprocess.DEVNULL, check=True)
        text = guide.read_text().replace(str(home), "<HOME>")
        # 本文の一致だけを数える。クライアントが実際に読んだ量は分からない。
        rules = [p.name for p in sorted((ROOT / "shared/rules").glob("*.md"))
                 if p.read_text().strip() in text]
        return len(text), rules, sorted(p.parent.name for p in skills.glob("*/SKILL.md"))


def summarize(rows):
    totals = defaultdict(lambda: dict(tasks=0, sessions=0, seconds=0, uncached=0, cached=0, output=0))
    for row in rows:
        t = totals[row["route"]]
        t["tasks"] += 1
        t["seconds"] += row["seconds"]
        for usage in row["usage"]:
            t["sessions"] += 1
            t["uncached"] += usage["input_tokens"] - usage["cached_input_tokens"]
            t["cached"] += usage["cached_input_tokens"]
            t["output"] += usage["output_tokens"]
    return totals


def main():
    binary = ROOT / "target/release/rkit"
    subprocess.run(["make", "build"], cwd=ROOT, stdout=subprocess.DEVNULL, check=True)
    print("インストール先 / エージェント / 指示の文字数 / 本文に含まれる規約 / 配布スキル数")
    for mode in (None, "interactive", "autonomous"):
        for agent in ("claude", "codex"):
            size, rules, skills = install(binary, agent, mode)
            print(mode or "手元", agent, size, ", ".join(rules) or "なし", len(skills))
    for targets in [("docs/setup.md",), ("src/auth/login.rs",), ("db/migrations/add.sql",),
                    ("db/migrations/add.sql", "src/auth/login.rs")]:
        for agent in ("claude", "codex"):
            size, rules, _ = install(binary, agent, "autonomous", targets)
            print("無人", agent, " + ".join(targets), size, ", ".join(rules) or "なし")
    rows = json.loads((HERE.parent / "orchestration/execution-results.json").read_text())
    print("過去の短い調査の合計 / 課題 / セッション / 秒 / キャッシュされていない入力 / キャッシュ入力 / 出力")
    for route, t in summarize(rows).items():
        print(route, t["tasks"], t["sessions"], f'{t["seconds"]:.2f}',
              t["uncached"], t["cached"], t["output"])


if __name__ == "__main__":
    main()
