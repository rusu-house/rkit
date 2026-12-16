# 載せ替えの計画

## 段階 1（済み）

共通のランナー（`evals/run.py`、`evals/runner/`）を作り、code-review-trigger と skill-routing を載せ替えた。両条件で 1 ケースずつ実際に流し、判定のページが出ることを確かめた。make check は evals/ の下の単体テストをすべて回す。

## 段階 2：残りの 6 本

各 eval の今の作りと、土台に足すものを並べる。

| eval | 比べる条件 | 起動 | 採点 | 土台に足すもの |
|---|---|---|---|---|
| plugin | rkit あり・なし | `claude plugin eval` | LLM（主張）23、正規表現 4、ファイルの有無 2、記録だけ 9 | LLM 採点（`runner.judge`）、rkit なしの条件、ケースごとの許可ツール |
| write-doc | docs スキルあり・なし | `claude -p`（分離なし） | ラウンド全体を Claude と Codex が自由記述でレビュー | LLM 採点、Skill の禁止。レビューを主張の合否に作り直す |
| decisions | 指示なし・変更前・今の方針文（route）、1 人目・2 人目（review） | `codex exec`、全ケースを 1 回で渡す | ラベルの完全一致 | codex の起動、条件を指示文で渡す形 |
| orchestration | 変更前・変更後の delegate スキル（context_split）、委譲の形 3 つ（batch） | `claude -p`、`codex exec`、`rkit worker exec` | 文字列の有無、手作業 | codex の起動。batch は複数エージェントの所要時間の比較 |
| model-impact | 指示なし・対話・無人、モデルと推論強度 | `claude -p --safe-mode`、`codex exec` | settings.json の完全一致 | 3 条件以上、モデルの軸、一時ホームへの rkit install |
| trials | bare・minimal・full | `codex exec` | Go を Wasm にして公開・非公開テスト | 3 条件以上、2 段目のレビュー、rkit session の検査 |
| review-playbook | rkit の実行ファイルと設定の組 | `rkit review start --full` | 既知の問題（`known`）と「必ず直す」の指摘の突き合わせ | 条件ごとの rkit の実行ファイル |

### 決めること

1. 3 条件以上とモデルの軸のコマンドの形。案：`--arm 名前=ディレクトリ` を繰り返し、最初の条件を基準にする。モデルは `--arm 名前=ディレクトリ:モデル` で条件ごとに変えられるようにする。
2. 条件が rkit のディレクトリでない eval（指示文だけ、rkit なし）の渡し方。案：条件は rkit のディレクトリか `none` にし、指示文の取り出し方は eval の run が決める。
3. モデルを呼ばない集計（decisions/learning.py、model-impact の session_report.py・outcomes.py・runtime.py・verify.py、trials の記録の再集計）の置き場。案：実際のセッションの記録を読む道具なので、評価のランナーに載せず `evals/notes/` の記録と並べるか、rkit の `session stats` に寄せる。
4. Go 側の変更を比べる方法。今はフックと `rkit` コマンドが両方の条件でインストール済みの同じ実行ファイルを呼ぶ。review-playbook は実行ファイルを条件にしている。案：条件の rkit のディレクトリで `make build` した実行ファイルを、試行ごとの PATH の先頭と `RKIT_BIN` に置き、hooks.json の呼び先もそれに替える。
5. 複数ターン・複数エージェントの試行（trials/replay.py、orchestration/batch.py）。案：`run` の中で `trial.claude` や codex を複数回呼ぶ形で表せるので、土台は変えない。

### 順番

1. plugin と write-doc：`runner.judge` を作る。LLM 採点の一致率を `--regrade` で測る。
2. decisions と orchestration：codex の起動（`trial.codex`）を作る。
3. model-impact、trials、review-playbook：決めること 1・2・4 を決めてから載せ替える。
4. acceptance を tests/ へ、harness-audit・実際のセッションの指標を evals/notes/ へ移す。

各段で、旧ランナーで測った値と同じ傾向が出るかを少ない回数で確かめてから、旧ランナーを消す。
