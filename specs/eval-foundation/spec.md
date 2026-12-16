# eval の共通の土台

## 困っていること

スキルや指示文を一つ変えても、「影響する eval を回す → 変更前と比べる → 取り込むか決める」を一本の流れで回せない。evals/ の各ディレクトリが別々のランナーを持ち、起動の仕方、条件の名前、結果の置き場、結果の形がそろっていないためである。

例：docs スキルの説明文を変えると、skill-routing・write-doc・plugin の 3 本に効く。回し方は `--variant`、`gen <round>`、`claude plugin eval` とばらばらで、結果は `.claude/hillclimb/`、`evals/results/write-doc/`、`evals/results/<時刻>/` に分かれる。変更前との比較が出るのは skill-routing だけで、残りは人が読み比べる。

## 解決した状態

```sh
python3 evals/run.py skill-routing write-doc --before <変更前の rkit> --after <変更後の rkit> --reps 3
```

この 1 回で、指定した eval を両条件で流し、eval をまたいだ判定を 1 ページ（`report.md`）に出す。判定は eval ごと、学習用と保留ケースごとに「改善／差なし／悪化／判定不能」のどれかになる。

## 決めたこと

### 1 eval の形

```
evals/<名前>/
  eval.py            run と grade（必須）、summarize（任意）
  cases.json         学習用のケース
  cases-heldout.json 保留ケース。改善する担当は読まない
  README.md          測っていること、ケースの作り方、過去の結果
```

- `run(case, trial)` は 1 試行を動かし、採点に使う観測（JSON にできる dict）を返す。エージェントの起動は `trial` の道具を使う。
- `grade(case, observed)` は名前つきの検査の合否（`{名前: bool}`）を返す。すべて通れば合格。
- `summarize(rows, cases)` は学習用の結果から、eval 固有の集計（例：スキルの取り違え）を Markdown の行で返す。
- `grade` が空の dict を返した試行は記録だけで、合格率に数えない。
- ケースは `id` を必ず持つ。それ以外のフィールドは eval が決める。
- 1 つの eval のケースファイルは学習用と保留ケースの 2 つだけにする。場面の違い（人の依頼、ハーネスの指示など）はケースのフィールドで分け、`--only` と `--tag` で絞る。

### 条件と実行

- `--before` と `--after` に rkit のディレクトリを渡す。片方だけなら、その条件だけを測る。
- 比べられるのはプラグインの中身（スキル、エージェント、指示、設定、hooks.json）だけ。フックと `rkit` コマンドは両方の条件でインストール済みの同じ実行ファイルを呼ぶので、Go 側の変更は差に出ない。`conditions.json` には条件ごとに、フックが呼ぶ実行ファイルのハッシュを残す。
- 内部では条件を名前つきの rkit の並びとして持ち、最初の条件を比べる基準にする。3 条件以上を比べる eval（model-impact、trials、decisions）を載せ替えるときに、コマンドの形を決める。
- 比べられるケースが 10 件に満たないときは判定不能にする。`--only` で 1 件だけ流すと、1 回の差で改善や悪化が出てしまうため。
- 2 条件は同じ実行の中で、ケース・回・条件の組をまぜた順に流す。時間帯による API の混み具合が両方に同じように効き、同じケースの同じ回どうしで比べられる。
- 結果は `.claude/hillclimb/<日時>/` に 1 回の実行をまとめて置く（Git の追跡対象外）。中身は `conditions.json`（ハーネスとケース、条件ごとのプラグインとフックが呼ぶ rkit のハッシュ、モデル、CLI の版）、`<eval>/results.jsonl`、`<eval>/errors.jsonl`、`<eval>/traces/`、`report.md`。
- 途中で止まった実行は `--resume <ディレクトリ>` で続ける。条件のハッシュが違えば断る。

### 分離

子のエージェントは利用者の環境から切り離す。既定は code-review-trigger で使ってきたものにそろえる。

- `--setting-sources project --strict-mcp-config --no-session-persistence`、利用者の CLAUDE.md・AGENTS.md の除外、自動メモリの無効化
- `CLAUDE_CODE_*`・`HERDR_*`・`RKIT_*`・`GIT_*`・`GH_*`・`GITHUB_*` を渡さない。`herdr` と `gh` は呼び出しを記録して失敗するスタブにする
- Git はフィクスチャの作者だけを書いた設定を読む。作業ディレクトリ名はランダムにし、正解を含めない
- codex は `--ignore-user-config --ephemeral` と、評価用の `CODEX_HOME` で起動する

### 記録

1 試行を `results.jsonl` の 1 行にする。

```json
{"eval": "skill-routing", "arm": "after", "split": "train", "case": "pr-check-ci", "rep": 0,
 "checks": {"skill": true}, "pass": true, "observed": {}, "usage": {}, "cost_usd": 0.12,
 "latency_s": 31.4, "attempt": 1}
```

実行環境の失敗（タイムアウト、API エラー、出力の打ち切り、想定外のモデル）は `errors.jsonl` に分け、採点しない。API エラーは間隔を空けて最大 3 回まで試す。

### 採点

- 機械で判定できる検査を先に使う。
- LLM の採点は `runner.judge` を通す。基準は確かめられる主張にし、5 段階の点数にしない。採点するモデルは測られるモデルと別にする。
- `python3 evals/run.py regrade <実行のディレクトリ>` で、記録した観測を採点し直し、前回との判定の一致率を出す。LLM の採点のぶれはこれで測る。

### 判定

eval ごと、学習用と保留ケースごとに次を出す。

- 条件ごとの合格率と 95% 信頼区間（Wilson）
- 変更後と変更前の差と、その 95% 信頼区間（ケース単位のブートストラップ）。区間が 0 より上なら改善、下なら悪化、0 をまたげば差なし
- どちらかの条件で実行環境の失敗が 1 割を超えたら判定不能
- 検査ごとの合格率、結果が入れ替わったケースの一覧、条件ごとの費用・トークン・時間
- 学習用が改善で保留ケースが差なしなら「合わせ込みの疑い」と添える
- 変更前の学習用が 95% 以上なら「品質の伸びしろが小さい。費用で比べる」と添える

### 承認

ハーネス（`evals/run.py`、`evals/runner/`、その eval のディレクトリ）のハッシュを `python3 evals/run.py approve <eval>` で記録する。承認後に変わっていたら実行を断る。改善する担当がハーネスやケースを書き換えて点を上げるのを防ぐ。

## 既存の eval の振り分け

| 振り分け | 対象 |
|---|---|
| 土台に載せ替える | code-review-trigger、skill-routing、write-doc、plugin、decisions、orchestration、model-impact、trials、review-playbook |
| tests/ へ移す | acceptance（rkit の実行ファイルの受け入れテスト） |
| evals/notes/ へ移す | harness-audit、README の「実際のセッションの指標」（実行するケースが無い記録）。公開リポジトリに docs/ が無いので evals/ の中に置く |

載せ替えたら、各ディレクトリの独自の起動・記録・集計のコードは消す。古い結果の形式を読む互換の層は作らない。

## 範囲外

- 変更したファイルから回す eval を自動で選ぶこと
- ケースの追加
- CI での自動実行（モデルを呼ぶので手動で回す）

## 完了条件

- 載せ替えた全 eval が `python3 evals/run.py` で回り、同じ形の `results.jsonl` と `report.md` を出す
- evals/ の下に、`runner/` 以外の起動・記録・集計のコードが残っていない
- `make check` が evals/ の下の単体テストをすべて回し、通る
- 各 eval で 1 ケースを両条件で実際に回し、判定ページが出ることを確かめる
