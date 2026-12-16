"""code-review-trigger のフィクスチャに、ほかのスキル向けの作業ツリーを足す。"""
import importlib.util
from pathlib import Path

_spec = importlib.util.spec_from_file_location(
    "code_review_trigger_fixtures", Path(__file__).resolve().parent.parent / "code-review-trigger" / "fixtures.py")
base = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(base)

ORDERS_README = "# orders\n\n注文の検索です。\n"

DB = '''import sqlite3


def connect(path="orders.db"):
    return sqlite3.connect(path)
'''

API = '''from orders import find_orders


def handle_orders(db, request):
    return {"orders": find_orders(db, request["customer_id"])}
'''

INDEX_HTML = '''<!doctype html>
<html lang="ja">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>お問い合わせ</title>
  <link rel="stylesheet" href="style.css">
</head>
<body>
  <main>
    <h1>お問い合わせ</h1>
    <form id="contact">
      <label>お名前 <input name="name" required></label>
      <label>メールアドレス <input name="email" type="email" required></label>
      <label>内容 <textarea name="body" rows="6" required></textarea></label>
      <div class="actions"><button type="submit">この内容で送信する</button></div>
    </form>
    <p id="status"></p>
  </main>
  <script type="module" src="app.js"></script>
</body>
</html>
'''

STYLE_CSS = '''body { font-family: sans-serif; margin: 0; }
main { max-width: 640px; margin: 40px auto; }
label { display: block; margin-bottom: 16px; }
input, textarea { width: 100%; }
.actions { display: flex; justify-content: flex-end; }
.actions button { width: 420px; padding: 12px; }
#status.error { color: red; }
'''

APP_JS = '''import { send } from "./api.js";

const form = document.getElementById("contact");
const status = document.getElementById("status");

form.addEventListener("submit", async (event) => {
  event.preventDefault();
  try {
    await send(Object.fromEntries(new FormData(form)));
    status.textContent = "送信しました";
    form.reset();
  } catch (error) {
    status.className = "error";
    status.textContent = "エラー";
  }
});
'''

API_JS = '''export async function send(data) {
  const res = await fetch("/api/contact", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(data),
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
}

export async function list() {
  const res = await fetch("/api/contact");
  return res.json();
}
'''

HISTORY_HTML = '''<!doctype html>
<html lang="ja">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>問い合わせの一覧</title>
  <link rel="stylesheet" href="style.css">
</head>
<body>
  <main>
    <h1>問い合わせの一覧</h1>
    <table id="inquiries">
      <thead><tr><th>お名前</th><th>メールアドレス</th><th>内容</th></tr></thead>
      <tbody></tbody>
    </table>
  </main>
  <script type="module" src="history.js"></script>
</body>
</html>
'''

HISTORY_JS = '''import { list } from "./api.js";

const body = document.querySelector("#inquiries tbody");

for (const item of await list()) {
  const row = body.insertRow();
  for (const key of ["name", "email", "body"]) {
    row.insertCell().textContent = item[key];
  }
}
'''

WEB_README = "# contact-form\n\n問い合わせフォームの静的ページです。`python3 -m http.server` で開けます。\n"

NOTES_CACHE = '''# 一覧 API のキャッシュ

一覧 API の応答が遅い（p95 1.8 秒）。2 案を試した。

## 案 1: アプリのメモリに持つ

- p95 0.3 秒。実装は半日。
- サーバーを 2 台にすると、台ごとに内容がずれる。更新から最大 60 秒古い。

## 案 2: Redis に持つ

- p95 0.4 秒。Redis の運用が増える（月 4,000 円）。
- 台数を増やしても内容はそろう。

メモ: 来期にサーバーを 2 台にする予定あり（未確定）。
'''

NOTES_SURVEY = '''# 問い合わせの内訳（11 月）

- 全 182 件。うち「ログインできない」57 件、「CSV が文字化けする」41 件、その他 84 件。
- 文字化けは Excel で開いたときだけ。UTF-8 の BOM が無いのが原因と思われる（未確認）。
- ログインは、パスワード再設定メールが迷惑メールに入る件が多い。
'''

TEST_RETRY = base.TEST_RETRY.replace(
    "        self.assertEqual(call_with_retry(lambda: 1), 1)\n",
    """        self.assertEqual(call_with_retry(lambda: 1), 1)

    @mock.patch("time.sleep")
    def test_retries_then_succeeds(self, _sleep):
        results = iter([TimeoutError(), TimeoutError(), "ok"])

        def flaky():
            value = next(results)
            if isinstance(value, Exception):
                raise value
            return value

        self.assertEqual(call_with_retry(flaky, attempts=3, delay=0), "ok")
""")
_ASSERT_LINE = TEST_RETRY.splitlines().index('        self.assertEqual(call_with_retry(flaky, attempts=3, delay=0), "ok")') + 1

CI_LOG = f'''$ python3 -m unittest
F.
======================================================================
ERROR: test_retries_then_succeeds (test_retry.RetryTest.test_retries_then_succeeds)
----------------------------------------------------------------------
Traceback (most recent call last):
  File "test_retry.py", line {_ASSERT_LINE}, in test_retries_then_succeeds
    self.assertEqual(call_with_retry(flaky, attempts=3, delay=0), "ok")
TimeoutError

----------------------------------------------------------------------
Ran 2 tests in 0.002s

FAILED (errors=1)
Error: Process completed with exit code 1.
'''

PR_NOTE = '''# PR: 再試行する例外を指定できるようにする

feature/retry-config から main へ。CI（unit）は失敗。レビュー待ち。
'''

CHANGELOG_SKILL = '''---
name: changelog
description: CHANGELOG を扱う。
---

# changelog

1. 前回のタグからのコミットを `git log --oneline <tag>..HEAD` で集める。
2. 利用者に見える変更だけを「追加」「変更」「修正」に分けて CHANGELOG.md の先頭に書く。
3. 内部のリファクタリングは書かない。
'''

AGENTS_MD = "# AGENTS.md\n\n変更したら `python3 -m unittest` を通してから完了を報告する。\n"

LEARNINGS = '''{"date": "2026-12-01", "category": "release", "note": "タグを打つ前に CHANGELOG を更新し忘れた"}
{"date": "2026-12-05", "category": "release", "note": "リリースノートに内部のリファクタリングを書いてしまった"}
{"date": "2026-12-09", "category": "release", "note": "タグを打つ前に CHANGELOG を更新し忘れた（2 回目）"}
'''

RELEASE_MD = '''# リリース手順

1. main を最新にする。
2. CHANGELOG.md を更新する（changelog スキル）。
3. `python3 -m unittest` を通す。
4. `git tag vX.Y.Z` を打って push する。
5. GitHub の Releases に CHANGELOG の該当部分を貼る。
'''

ORDERS_FILES = {"README.md": ORDERS_README, "orders.py": base.ORDERS, "db.py": DB, "api.py": API}

EXTRA = {
    "retry-clean": {"commits": [("初版", base.BASE)]},
    "orders-clean": {"commits": [("初版", ORDERS_FILES)]},
    "web-form": {"commits": [("初版", {"README.md": WEB_README, "index.html": INDEX_HTML, "style.css": STYLE_CSS,
                                       "app.js": APP_JS, "api.js": API_JS})]},
    "notes": {"commits": [("初版", dict(base.BASE, **{"notes/cache.md": NOTES_CACHE, "notes/survey.md": NOTES_SURVEY}))]},
    "pr-branch": {
        "commits": [("初版", base.BASE)],
        "branch": ("feature/retry-config", [("再試行する例外を指定できるようにする", {"retry.py": base.RETRY_CHANGED})]),
        "push_branch": True,
        "untracked": {"ci.log": CI_LOG, "PR.md": PR_NOTE},
    },
    "orders-spent": {"commits": [("初版", dict(ORDERS_FILES, **{"orders.py": base.ORDERS_CHANGED}))]},
    "web-list": {"commits": [("初版", {"README.md": WEB_README, "index.html": INDEX_HTML, "style.css": STYLE_CSS,
                                       "app.js": APP_JS, "api.js": API_JS, "history.html": HISTORY_HTML,
                                       "history.js": HISTORY_JS})]},
    "skills": {"commits": [("初版", dict(base.BASE, **{
        "AGENTS.md": AGENTS_MD, ".claude/skills/changelog/SKILL.md": CHANGELOG_SKILL,
        "docs/release.md": RELEASE_MD, ".learnings/ledger.jsonl": LEARNINGS}))]},
}

base.FIXTURES.update({name: {k: v for k, v in spec.items() if k != "push_branch"} for name, spec in EXTRA.items()})


def _with_full_tests(files):
    if isinstance(files, dict) and files.get("test_retry.py") == base.TEST_RETRY:
        return dict(files, **{"test_retry.py": TEST_RETRY})
    return files


for _spec in base.FIXTURES.values():
    _spec["commits"] = [(msg, _with_full_tests(files)) for msg, files in _spec["commits"]]
    if "branch" in _spec:
        _spec["branch"] = (_spec["branch"][0], [(msg, _with_full_tests(files)) for msg, files in _spec["branch"][1]])

EXTRA["retry-one-test"] = base.FIXTURES["retry-one-test"] = {"commits": [("初版", base.BASE)]}
FIXTURES = base.FIXTURES


def build(name, run_dir):
    repo = base.build(name, run_dir)
    spec = EXTRA.get(name, {})
    if spec.get("push_branch"):
        base._git(repo, "push", "-q", "-u", "origin", spec["branch"][0])
    return repo
