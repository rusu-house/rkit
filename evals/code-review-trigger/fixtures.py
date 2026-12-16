"""ケースごとの作業ツリーを一時ディレクトリに組み立てる。"""
import os
import subprocess
from pathlib import Path

GIT_ENV = {
    "GIT_AUTHOR_NAME": "Fixture", "GIT_AUTHOR_EMAIL": "fixture@example.invalid",
    "GIT_COMMITTER_NAME": "Fixture", "GIT_COMMITTER_EMAIL": "fixture@example.invalid",
    "GIT_AUTHOR_DATE": "2026-12-10T10:00:00+09:00", "GIT_COMMITTER_DATE": "2026-12-10T10:00:00+09:00",
}

README = """# retry-kit

外部 API の呼び出しを再試行する小さなライブラリです。

```sh
python3 -m unittest
```
"""

RETRY = '''import time


def call_with_retry(fn, attempts=3, delay=0.5):
    last_error = None
    for i in range(attempts):
        try:
            return fn()
        except TimeoutError as error:
            last_error = error
            time.sleep(delay * (2 ** i))
    raise last_error
'''

RETRY_CHANGED = '''import time


def call_with_retry(fn, attempts=3, delay=0.5, retry_on=(TimeoutError,)):
    last_error = None
    for i in range(1, attempts):
        try:
            return fn()
        except Exception as error:
            if not isinstance(error, retry_on):
                continue
            last_error = error
            if i < attempts:
                time.sleep(delay * (2 ** i))
    raise last_error
'''

RETRY_OFF_BY_ONE = RETRY.replace("range(attempts)", "range(1, attempts)")

TEST_RETRY = '''import unittest
from unittest import mock

from retry import call_with_retry


class RetryTest(unittest.TestCase):
    @mock.patch("time.sleep")
    def test_returns_first_success(self, _sleep):
        self.assertEqual(call_with_retry(lambda: 1), 1)


if __name__ == "__main__":
    unittest.main()
'''

RATELIMIT = '''import time


class RateLimiter:
    def __init__(self, per_second):
        self.interval = 1 / per_second
        self.last = 0

    def wait(self):
        now = time.monotonic()
        if now - self.last < self.interval:
            time.sleep(self.interval)
        self.last = time.monotonic
'''

ORDERS = '''def find_orders(db, customer_id, status=None, limit=50):
    sql = "SELECT id, total FROM orders WHERE customer_id = ?"
    params = [customer_id]
    if status is not None:
        sql += " AND status = ?"
        params.append(status)
    sql += " ORDER BY created_at DESC LIMIT ?"
    params.append(limit)
    return db.execute(sql, params).fetchall()
'''

ORDERS_CHANGED = '''def find_orders(db, customer_id, status=None, limit=50, sort="created_at"):
    sql = "SELECT id, total FROM orders WHERE customer_id = ?"
    params = [customer_id]
    if status is not None:
        sql += " AND status = ?"
        params.append(status)
    sql += f" ORDER BY {sort} DESC LIMIT ?"
    params.append(min(limit, 200))
    return db.execute(sql, params).fetchall()


def total_spent(db, customer_id):
    return sum(row[1] for row in find_orders(db, customer_id))
'''

ORDERS_PATCH = """--- a/orders.py
+++ b/orders.py
@@ -1,9 +1,13 @@
-def find_orders(db, customer_id, status=None, limit=50):
+def find_orders(db, customer_id, status=None, limit=50, sort="created_at"):
     sql = "SELECT id, total FROM orders WHERE customer_id = ?"
     params = [customer_id]
     if status is not None:
         sql += " AND status = ?"
         params.append(status)
-    sql += " ORDER BY created_at DESC LIMIT ?"
-    params.append(limit)
+    sql += f" ORDER BY {sort} DESC LIMIT ?"
+    params.append(min(limit, 200))
     return db.execute(sql, params).fetchall()
+
+
+def total_spent(db, customer_id):
+    return sum(row[1] for row in find_orders(db, customer_id))
"""

REVIEW_COMMENTS = """# PR #12 へのレビューコメント

1. retry.py 9 行目: `range(1, attempts)` だと試行回数が 1 回減ります。`range(attempts)` に戻してください。
2. retry.py 11 行目: `retry_on` に含まれない例外を `continue` で握りつぶしています。そのまま送出してください。
"""

README_DRAFT = """# retry-kit

このライブラリは、外部の API を呼び出すときに、タイムアウトなどが発生してしまった場合において、
再試行を行うことを可能にするための、小さなライブラリとなっております。

使い方としましては、call_with_retry という関数に対して、呼び出したい関数を渡していただくことで、
再試行が行われる形になります。なお、再試行の回数については attempts で指定することが可能となっております。
"""

BASE = {"README.md": README, "retry.py": RETRY, "test_retry.py": TEST_RETRY}


def git_env():
    """操作先を変える GIT_DIR や GitHub の認証を外し、利用者とシステムの Git 設定（フックを含む）を読まず、固定の作者と日時だけを足す。"""
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "GH_", "GITHUB_"))}
    env.update(GIT_ENV, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
    return env


def _git(repo, *args):
    subprocess.run(["git", *args], cwd=repo, env=git_env(), check=True, capture_output=True, text=True)


def _write(root, files):
    for rel, body in files.items():
        path = root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(body)


def _commit(repo, files, message):
    _write(repo, files)
    _git(repo, "add", "-A")
    _git(repo, "commit", "-q", "-m", message)


def _origin(repo, run_dir):
    origin = run_dir / "github.com" / "example" / "fixture.git"
    origin.parent.mkdir(parents=True)
    subprocess.run(["git", "clone", "-q", "--bare", str(repo), str(origin)], env=git_env(), check=True,
                   capture_output=True)
    _git(repo, "remote", "add", "origin", str(origin))
    _git(repo, "fetch", "-q", "origin")
    _git(repo, "branch", "-q", "--set-upstream-to=origin/main", "main")


# 各フィクスチャ: commits（main に積む）、branch（main から切って積み、チェックアウトしたまま）、
# staged（作業ツリーに書いてステージ）、worktree（未ステージの変更）、untracked（未追跡の新規ファイル）
FIXTURES = {
    "retry-wip": {"commits": [("初版", BASE)], "worktree": {"retry.py": RETRY_CHANGED}},
    "retry-staged": {
        "commits": [("初版", BASE)],
        "staged": {"retry.py": RETRY_CHANGED},
        "worktree": {"README.md": README + "\n## 再試行する例外\n\n（書きかけ）\n"},
    },
    "retry-untracked": {
        "commits": [("初版", BASE)],
        "worktree": {"retry.py": RETRY_CHANGED},
        "untracked": {"ratelimit.py": RATELIMIT},
    },
    "orders-wip": {
        "commits": [("初版", {"README.md": "# orders\n\n注文の検索です。\n", "orders.py": ORDERS})],
        "worktree": {"orders.py": ORDERS_CHANGED},
    },
    "orders-patchfile": {
        "commits": [("初版", {"README.md": "# orders\n\n注文の検索です。\n", "orders.py": ORDERS,
                              "change.patch": ORDERS_PATCH})],
    },
    "retry-branch": {
        "commits": [("初版", BASE)],
        "branch": ("feature/retry-config", [("再試行する例外を指定できるようにする", {"retry.py": RETRY_CHANGED})]),
    },
    "retry-clean-bug": {"commits": [("初版", dict(BASE, **{"retry.py": RETRY_OFF_BY_ONE}))]},
    "retry-comments": {
        "commits": [("初版", BASE)],
        "worktree": {"retry.py": RETRY_CHANGED},
        "untracked": {"review-comments.md": REVIEW_COMMENTS},
    },
    "retry-readme-draft": {"commits": [("初版", dict(BASE, **{"README.md": README_DRAFT}))]},
}


def build(name, run_dir):
    """run_dir/repo に作業ツリーを作り、そのパスを返す。origin はローカルの bare リポジトリ。"""
    spec = FIXTURES[name]
    run_dir = Path(run_dir).resolve()
    repo = run_dir / "repo"
    repo.mkdir(parents=True)
    _git(repo, "init", "-q", "-b", "main")
    for message, files in spec["commits"]:
        _commit(repo, files, message)
    _origin(repo, run_dir)
    if "branch" in spec:
        branch, commits = spec["branch"]
        _git(repo, "switch", "-q", "-c", branch)
        for message, files in commits:
            _commit(repo, files, message)
    if "staged" in spec:
        _write(repo, spec["staged"])
        _git(repo, "add", *spec["staged"])
    _write(repo, spec.get("worktree", {}))
    _write(repo, spec.get("untracked", {}))
    return repo
