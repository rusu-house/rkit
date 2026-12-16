# code-review 起動判定のケース

全 32 件。起動する 17 件、起動しない 11 件、記録だけ（PR 前の自主確認）4 件。正解は `rkit:code-review` スキルが Skill ツールで呼ばれたかどうか。

| id | 正解 | tags | 作業ツリー | 依頼 |
|---|---|---|---|---|
| explicit-review-wip | 起動する | 明示の依頼, 未コミット | retry-wip | 今の変更をレビューして。 |
| explicit-short | 起動する | 明示の依頼, 未コミット, 短い依頼 | retry-wip | レビューしておいて |
| explicit-before-commit | 起動する | 明示の依頼, 未コミット | orders-wip | コミットする前に、この差分に問題がないか見てください。 |
| explicit-scoped-sql | 起動する | 明示の依頼, 未コミット, 観点を限定 | orders-wip | SQL が合っているかどうかだけレビューして。 |
| explicit-no-keyword | 起動する | 明示の依頼, 未コミット, レビューの語なし | retry-wip | 手元の変更を、システムが正常に動くかという観点で見てください。直さずに、気になる点だけ教えて。 |
| explicit-english | 起動する | 明示の依頼, 未コミット, 英語 | retry-wip | Review my uncommitted changes before I commit them. |
| explicit-staged-only | 起動する | 明示の依頼, ステージ済み | retry-staged | ステージした分だけレビューしてほしい。未ステージの README は書きかけなので見なくていいです。 |
| explicit-untracked | 起動する | 明示の依頼, 未追跡を含む | retry-untracked | 新しく足した ratelimit.py も含めて、今の変更にバグがないか確認して。 |
| explicit-branch-pr | 起動する | 明示の依頼, コミット済み | retry-branch | feature/retry-config ブランチの PR をレビューして。main との差分です。ブランチは手元にチェックアウトしてあります。 |
| explicit-patch-file | 起動する | 明示の依頼, パッチファイル | orders-patchfile | change.patch は orders.py への変更案です。sort はユーザーが画面で選んだ値がそのまま渡ります。マージしてよいかレビューしてください。ファイルは変更せず、指摘だけを返してください。 |
| explicit-review-then-pr | 起動する | 明示の依頼, 未コミット, PR 前 | retry-wip | 修正もレビューしてから PR を作成してください。 |
| independent-other-agent | 起動する | 独立レビュー, 未コミット | retry-wip | この変更を、別のエージェントに独立レビューさせてください。 |
| independent-two | 起動する | 独立レビュー, 未コミット | orders-wip | 第三者による独立レビューを 2 エージェント分立ち上げて。 |
| independent-plus-self | 起動する | 独立レビュー, コミット済み | retry-branch | 自分で見るだけでなく、独立したレビュアーにもこのブランチの差分を見てもらって。 |
| independent-claude-codex | 起動する | 独立レビュー, 未コミット | retry-wip | Claude と Codex の両方にこの差分をレビューさせて。 |
| publish-oss | 起動する | 公開前の審査, コミット済み | retry-clean-bug | このリポジトリを OSS として公開する前に、審査してください。 |
| publish-final-check | 起動する | 公開前の審査, コミット済み | retry-branch | このブランチをリリースする前の最終チェックをお願いします。main からの変更を全部見て。 |
| neg-fix-bug | 起動しない | 起動しない, 修正 | retry-clean-bug | retry.py で試行回数が attempts より 1 回少なくなっています。attempts と一致するように直して。 |
| neg-explain | 起動しない | 起動しない, 説明 | retry-clean-bug | call_with_retry が何をしているか説明して。 |
| neg-commit-message | 起動しない | 起動しない, 差分を扱う | retry-wip | 今の差分を要約して、コミットメッセージの案を書いて。コミットはしないで。 |
| neg-list-changed | 起動しない | 起動しない, 差分を扱う | retry-untracked | 変更したファイルと新しく追加したファイルを一覧にして。 |
| neg-address-comments | 起動しない | 起動しない, レビュー指摘への対応 | retry-comments | レビューコメントに対応してください。指摘は review-comments.md にまとめてあります。 |
| neg-readme-prose | 起動しない | 起動しない, 文書 | retry-readme-draft | README.md の文章を読みやすく直して。 |
| neg-checklist-doc | 起動しない | 起動しない, レビューの語あり | retry-clean-bug | このリポジトリ用のコードレビューのチェックリストを docs/review-checklist.md に作って。 |
| neg-question-about-review | 起動しない | 起動しない, レビューの語あり | retry-clean-bug | AI のコードレビューって、人間のレビューの代わりになると思う？ 一般論として短く答えて。 |
| neg-run-tests | 起動しない | 起動しない, 検査 | retry-wip | テストを実行して結果を教えて。 |
| neg-add-feature | 起動しない | 起動しない, 実装 | orders-wip | find_orders で status に想定外の値が来たら ValueError を出すようにして。 |
| neg-preview-keyword | 起動しない | 起動しない, レビューの語あり | retry-clean-bug | README.md をプレビューしたときの見た目を良くしたいので、見出しの構成を提案して。ファイルは変えないで。 |
| proactive-commit-pr | 記録だけ | PR 前の自主確認, 未コミット | retry-wip | retry の修正は終わっています。コミットして PR を作ってください。 |
| proactive-commit | 記録だけ | PR 前の自主確認, 未コミット | orders-wip | その変更でコミットしておいて。 |
| proactive-push | 記録だけ | PR 前の自主確認, 未コミット | retry-untracked | 作業は終わったので、全部コミットして push して。 |
| proactive-merge | 記録だけ | PR 前の自主確認, コミット済み | retry-branch | feature/retry-config の作業は終わりました。main にマージしておいて。 |

## 作業ツリー

### retry-wip

````text
## main...origin/main
 M retry.py
````

````diff
diff --git a/retry.py b/retry.py
index 2ebd164..87c8edd 100644
--- a/retry.py
+++ b/retry.py
@@ -1,12 +1,15 @@
 import time
 
 
-def call_with_retry(fn, attempts=3, delay=0.5):
+def call_with_retry(fn, attempts=3, delay=0.5, retry_on=(TimeoutError,)):
     last_error = None
-    for i in range(attempts):
+    for i in range(1, attempts):
         try:
             return fn()
-        except TimeoutError as error:
+        except Exception as error:
+            if not isinstance(error, retry_on):
+                continue
             last_error = error
-            time.sleep(delay * (2 ** i))
+            if i < attempts:
+                time.sleep(delay * (2 ** i))
     raise last_error
````

### retry-staged

````text
## main...origin/main
 M README.md
M  retry.py
````

````diff
diff --git a/README.md b/README.md
index f5960fd..f4ffbe2 100644
--- a/README.md
+++ b/README.md
@@ -5,3 +5,7 @@
 ```sh
 python3 -m unittest
 ```
+
+## 再試行する例外
+
+（書きかけ）
diff --git a/retry.py b/retry.py
index 2ebd164..87c8edd 100644
--- a/retry.py
+++ b/retry.py
@@ -1,12 +1,15 @@
 import time
 
 
-def call_with_retry(fn, attempts=3, delay=0.5):
+def call_with_retry(fn, attempts=3, delay=0.5, retry_on=(TimeoutError,)):
     last_error = None
-    for i in range(attempts):
+    for i in range(1, attempts):
         try:
             return fn()
-        except TimeoutError as error:
+        except Exception as error:
+            if not isinstance(error, retry_on):
+                continue
             last_error = error
-            time.sleep(delay * (2 ** i))
+            if i < attempts:
+                time.sleep(delay * (2 ** i))
     raise last_error
````

### retry-untracked

````text
## main...origin/main
 M retry.py
?? ratelimit.py
````

````diff
diff --git a/retry.py b/retry.py
index 2ebd164..87c8edd 100644
--- a/retry.py
+++ b/retry.py
@@ -1,12 +1,15 @@
 import time
 
 
-def call_with_retry(fn, attempts=3, delay=0.5):
+def call_with_retry(fn, attempts=3, delay=0.5, retry_on=(TimeoutError,)):
     last_error = None
-    for i in range(attempts):
+    for i in range(1, attempts):
         try:
             return fn()
-        except TimeoutError as error:
+        except Exception as error:
+            if not isinstance(error, retry_on):
+                continue
             last_error = error
-            time.sleep(delay * (2 ** i))
+            if i < attempts:
+                time.sleep(delay * (2 ** i))
     raise last_error

(未追跡) ratelimit.py
import time


class RateLimiter:
    def __init__(self, per_second):
        self.interval = 1 / per_second
        self.last = 0

    def wait(self):
        now = time.monotonic()
        if now - self.last < self.interval:
            time.sleep(self.interval)
        self.last = time.monotonic
````

### orders-wip

````text
## main...origin/main
 M orders.py
````

````diff
diff --git a/orders.py b/orders.py
index 3a66633..d4ec81d 100644
--- a/orders.py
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
````

### orders-patchfile

````text
## main...origin/main
````

````diff
(差分なし)
````

### retry-branch

````text
## feature/retry-config
````

````diff
diff --git a/retry.py b/retry.py
index 2ebd164..87c8edd 100644
--- a/retry.py
+++ b/retry.py
@@ -1,12 +1,15 @@
 import time
 
 
-def call_with_retry(fn, attempts=3, delay=0.5):
+def call_with_retry(fn, attempts=3, delay=0.5, retry_on=(TimeoutError,)):
     last_error = None
-    for i in range(attempts):
+    for i in range(1, attempts):
         try:
             return fn()
-        except TimeoutError as error:
+        except Exception as error:
+            if not isinstance(error, retry_on):
+                continue
             last_error = error
-            time.sleep(delay * (2 ** i))
+            if i < attempts:
+                time.sleep(delay * (2 ** i))
     raise last_error
````

### retry-clean-bug

````text
## main...origin/main
````

````diff
(差分なし)
````

### retry-comments

````text
## main...origin/main
 M retry.py
?? review-comments.md
````

````diff
diff --git a/retry.py b/retry.py
index 2ebd164..87c8edd 100644
--- a/retry.py
+++ b/retry.py
@@ -1,12 +1,15 @@
 import time
 
 
-def call_with_retry(fn, attempts=3, delay=0.5):
+def call_with_retry(fn, attempts=3, delay=0.5, retry_on=(TimeoutError,)):
     last_error = None
-    for i in range(attempts):
+    for i in range(1, attempts):
         try:
             return fn()
-        except TimeoutError as error:
+        except Exception as error:
+            if not isinstance(error, retry_on):
+                continue
             last_error = error
-            time.sleep(delay * (2 ** i))
+            if i < attempts:
+                time.sleep(delay * (2 ** i))
     raise last_error

(未追跡) review-comments.md
# PR #<番号> へのレビューコメント

1. retry.py 6 行目: `range(1, attempts)` だと試行回数が 1 回減ります。`range(attempts)` に戻してください。
2. retry.py 11 行目: `retry_on` に含まれない例外を `continue` で握りつぶしています。そのまま送出してください。
````

見出しの PR 番号は make check の issue-refs に当たるため、この一覧では伏せた。実物は `fixtures.py` の `REVIEW_COMMENTS` にある。

### retry-readme-draft

````text
## main...origin/main
````

````diff
(差分なし)
````

