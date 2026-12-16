"""フィクスチャの作業ツリーを、利用者の Git の設定とフックを読まずに組み立てる。

spec のキー:
  commits     main に積む (メッセージ, {パス: 本文}) の列
  branch      (名前, commits) main から切って積み、チェックアウトしたままにする
  push_branch branch を origin に push し、上流に設定する
  staged      作業ツリーに書いてステージする
  worktree    未ステージの変更
  untracked   未追跡の新規ファイル
"""
import os
import subprocess
from pathlib import Path

from runner.sandbox import AUTHOR

DATE = "2026-12-10T10:00:00+09:00"


def git_env():
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "GH_", "GITHUB_"))}
    env.update(GIT_AUTHOR_NAME=AUTHOR["name"], GIT_AUTHOR_EMAIL=AUTHOR["email"], GIT_AUTHOR_DATE=DATE,
               GIT_COMMITTER_NAME=AUTHOR["name"], GIT_COMMITTER_EMAIL=AUTHOR["email"], GIT_COMMITTER_DATE=DATE,
               GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
    return env


def git(repo, *args):
    subprocess.run(["git", *args], cwd=repo, env=git_env(), check=True, capture_output=True, text=True)


def write(root, files):
    for rel, body in files.items():
        path = Path(root) / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(body)


def commit(repo, files, message):
    write(repo, files)
    git(repo, "add", "-A")
    git(repo, "commit", "-q", "-m", message)


def add_origin(repo, work):
    origin = Path(work) / "github.com" / "example" / "fixture.git"
    origin.parent.mkdir(parents=True)
    subprocess.run(["git", "clone", "-q", "--bare", str(repo), str(origin)], env=git_env(), check=True,
                   capture_output=True)
    git(repo, "remote", "add", "origin", str(origin))
    git(repo, "fetch", "-q", "origin")
    git(repo, "branch", "-q", "--set-upstream-to=origin/main", "main")


def build(spec, work):
    """work/repo に作業ツリーを作り、そのパスを返す。origin は work の下の bare リポジトリ。"""
    work = Path(work).resolve()
    repo = work / "repo"
    repo.mkdir(parents=True)
    git(repo, "init", "-q", "-b", "main")
    for message, files in spec["commits"]:
        commit(repo, files, message)
    add_origin(repo, work)
    if "branch" in spec:
        branch, commits = spec["branch"]
        git(repo, "switch", "-q", "-c", branch)
        for message, files in commits:
            commit(repo, files, message)
        if spec.get("push_branch"):
            git(repo, "push", "-q", "-u", "origin", branch)
    if "staged" in spec:
        write(repo, spec["staged"])
        git(repo, "add", *spec["staged"])
    write(repo, spec.get("worktree", {}))
    write(repo, spec.get("untracked", {}))
    return repo
