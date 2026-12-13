# レビューと再発防止策の効果を測る

## 追加のレビューで見つかった箇所

`rkit review stats` の `by_team_size` はレビュー人数別の集計です。`slots` は設定順に並びます。同じモデルを複数回使った場合も別々に数えます。

- `comparable_first_rounds` は、全員が同じコミットを初回に判定でき、必須指摘の場所を特定できたレビュー数です。0 件なら追加効果は未測定です。
- `first_must_fix_locations` は各エージェントが初回に「必ず直す」とした箇所数です。`new_vs_previous_slots` は先に並ぶエージェントが指摘していない箇所数、`exclusive_locations` はそのエージェントだけが指摘した箇所数です。同一ファイルの同じ開始行を 1 箇所とします。同じ原因が別の行で報告される場合もあり、実際の不具合数や正答率は別途確認が必要です。
- `reports` は再確認も含む報告数です。`recorded_native_calls` と `native_duration_ms`、`native_tokens`、`native_cost_usd` は中断や再試行を含む記録済みの CLI 実行が対象です。`observed_reviews` は各値を取得できたレビュー数で、`sum` はその合計です。観測がなければ合計は `null` です。並列実行した時間も足し合わせます。

判定や権限は変わりません。人数を変える前に、同じ課題で見逃しと誤報も比較してください。

## 同じ失敗の再発

### リポジトリの対策を比較する

`rkit memory candidates` は両 CLI のシグナルとレビュー指摘を未確認の候補として扱います。リポジトリ識別子がない旧記録は同じパスにあっても取り込みません。手元で根拠を確認し、再現できるものはまず回帰テストにします。確認済みの失敗は `rkit memory retro` で記録します。出所が複数でも同じ `issue` と匿名の `--task-id` を使います。

`rkit memory catalog` の定型文だけが対策になります。保管場所は通常 `~/.local/state/rkit/memory` です。CLI の設定やスキルの更新とは独立しています。同じ Git 作業ツリーとそのリンクされた作業ツリーで共有し、別のクローンでは共有しません。個人設定は明示的に `--personal` を指定した場合に限り、専用の定型文を全リポジトリで使えます。

承認・変更・停止・削除は利用者が端末で確認します。編集後のフックは該当ファイルの差分があるとき、失敗の記録時は失敗の種類が一致するときだけ、利用できるローカル端末に表示します。既存の承認ではモデルに何も渡しません。端末がないときも `rkit memory recall` を使えます。対策を削除しても確認済みの事実と計測値は残ります。

再現できる失敗は通常の検査に回帰テストを加えて防ぎます。モデルの判断も必要なら、利用者が例えば `rkit memory approve --issue stale-check --path solution.go --agent` で個別に許可します。一致したときだけ Claude Code や Codex のフックが `rkit memory catalog --issue stale-check` のように定型 ID を参照するコマンドを返します。コマンドの実行や修正は強制しません。記録の原文、ファイル名、個人設定は渡しません。同じ条件を `--agent` なしで再承認すると、モデルへの通知を停止できます。

通常の編集フックや Bash の失敗通知がリポジトリの承認済み条件に一致すると、端末や `--agent` の有無にかかわらず、初回に未判定の遭遇を記録します。失敗を自動記録するのは、作業ディレクトリに対応する設定ファイルがある単独のコマンド（`go test ./...` や `npm test` など）に限ります。複合コマンド、ワークスペースへの委譲、任意のスクリプト（npm は既知の単純な実行形式のみ対応）、別の作業ディレクトリ、中断や訂正の候補は除きます。`legacy` など自動判定できない条件には手動の記録が必要です。識別にはターン ID、なければセッション ID を使います。後者では同一セッションの複数依頼が一件にまとまります。どちらもない場合や、フックを通らない変更、ワーカーや相談役の実行は集計対象外です。

`rkit memory export` の該当行の `task_id` を `hash:` に続けて `observe` または `retro` の `--task-id` に指定すると、同じ行を更新できます。結果を確認するまでは未判定のまま残します。未判定を含む期間は再発率が `null` になります。失敗時だけ発火する条件では成功例を自動収集できないため、比較にはパス条件を使うか、対象の成功例も手動で記録してください。

対策を適用する前から、失敗の有無にかかわらず同じ条件に該当した依頼を記録します。条件の識別子と期間は、結果を見る前に決めます。遭遇時に `rkit memory observe --issue stale-check --task-id task1 --outcome pending` を実行し、確認後に同じ ID で `--outcome pass --seconds 45` または `--outcome incident --seconds 45` に更新します。最初の記録時刻が採用されます。失敗は retro での確認が必要です。比較の中央日時には `rkit memory status` の承認日時を使います。対策の変更や停止をまたぐ期間は分けてください。

```sh
rkit memory export | python3 -B evals/decisions/learning.py - \
  --issue stale-check --window 2026-01-01T00:00:00Z 2026-02-01T00:00:00Z 2026-03-01T00:00:00Z
```

`-` を指定すると、標準入力の JSON にある該当依頼の一覧（`exposures`）と確認済みの失敗（`ledger`）だけを使います。個人の台帳や未確認の候補は加えません。依頼の識別子や本文は集計結果に含まれません。

`comparison.before` と `comparison.after` で再発率（`rate`）、所要時間を記録した件数（`timed`）、平均秒数（`mean_elapsed_seconds`）、中央値（`median_elapsed_seconds`）を確認します。`rate_delta`、`mean_elapsed_seconds_delta`、`median_elapsed_seconds_delta` は対策後の値から対策前の値を引いた差です。所要時間が欠けた期間の平均・中央値と前後差は `null` です。

### 従来の学習台帳を使う

次の例は Codex の標準の保存先を使います。コマンドは台帳とアーカイブを読み、分類ごとの件数だけを表示します。推測を含むシグナルと、確認したミスを分けます。台帳の本文、作業名や ID は出力しません。

```sh
python3 -B evals/decisions/learning.py ~/.codex/rkit/learnings
```

対策の前後を比べるときは、先に原因、再現条件、対象の期間と最低件数を決めます。確認したミスを記録する際に、台帳の行に原因を表す `issue` と依頼を表す `task_id` を追加します。対策後の再発には `issue` と同じ値を `recurrence_of` に指定しても構いません。どちらも個人情報を含まない ID を使います。

同じ条件に遭遇した依頼を、成功したものも含めてリポジトリ外の JSON Lines ファイルに記録します。1 件の依頼につき同じ条件は 1 行です。`ts` は条件に遭遇した日時で、タイムゾーンが必要です。`assessed` は失敗の有無を確認したかどうかを表します。所要時間（秒）を `elapsed_seconds` に、依頼の総費用を `cost_usd` に記録できます。

```json
{"task_id":"sample-01","issue":"stale-check","ts":"2026-01-03T12:00:00Z","assessed":true,"elapsed_seconds":45,"cost_usd":0.5}
```

```sh
python3 -B evals/decisions/learning.py ~/.codex/rkit/learnings \
  --exposures "$HOME/exposures.jsonl" --issue stale-check --minimum 20 \
  --window 2026-01-01T00:00:00Z 2026-02-01T00:00:00Z 2026-03-01T00:00:00Z
```

### 比較結果の読み方

開始日時を含み、終了日時を含みません。中央の日時から対策後です。再発率は、確認したミスがある依頼数を同じ条件に遭遇した依頼数で割ります。再試行は重複して数えません。費用は依頼 1 件あたりの平均額を比較し、欠測があれば差額を出しません。

対象なしは `no_exposure`、最低件数に届かない場合や未確認・照合できない記録がある場合は `insufficient_evidence` です。再発率が下がらなければ `review_removal`、下がっても平均費用が上がれば `review_added_cost` と表示します。前後の差だけで因果関係は判断できません。対策の削除や共通プロンプトへの追加は自動で行いません。
