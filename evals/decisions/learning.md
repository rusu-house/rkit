# レビューと再発防止策の効果を測る

## 追加のレビューで見つかった箇所

`rkit review stats` の `by_team_size` はレビュー人数別の集計です。`slots` は設定順に並びます。同じモデルを複数回使った場合も別々に数えます。

- `comparable_first_rounds` は、全員が同じコミットを初回に判定でき、必須指摘の場所を特定できたレビュー数です。0 件なら追加効果は未測定です。
- `first_must_fix_locations` は各エージェントが初回に「必ず直す」とした箇所数です。`new_vs_previous_slots` は先に並ぶエージェントが指摘していない箇所数、`exclusive_locations` はそのエージェントだけが指摘した箇所数です。同一ファイルの同じ開始行を 1 箇所とします。同じ原因が別の行で報告される場合もあり、実際の不具合数や正答率は別途確認が必要です。
- `reports` は再確認も含む報告数です。`recorded_native_calls` と `native_duration_ms`、`native_tokens`、`native_cost_usd` は中断や再試行を含む記録済みの CLI 実行が対象です。`observed_reviews` は各値を取得できたレビュー数で、`sum` はその合計です。観測がなければ合計は `null` です。並列実行した時間も足し合わせます。

判定や権限は変わりません。人数を変える前に、同じ課題で見逃しと誤報も比較してください。

## 同じ失敗の再発

次の例は Codex の標準の保存先を使います。コマンドは台帳とアーカイブを読み、分類ごとの件数だけを表示します。推測を含むシグナルと、確認したミスを分けます。台帳の本文、作業名や ID は出力しません。

```sh
python3 -B evals/decisions/learning.py ~/.codex/rkit/learnings
```

対策の前後を比べるときは、先に原因、再現条件、対象の期間と最低件数を決めます。確認したミスを記録する際に、台帳の行に原因を表す `issue` と依頼を表す `task_id` を追加します。対策後の再発には `issue` と同じ値を `recurrence_of` に指定しても構いません。どちらも個人情報を含まない ID を使います。

同じ条件に遭遇した依頼を、成功したものも含めてリポジトリ外の JSON Lines ファイルに記録します。1 件の依頼につき同じ条件は 1 行です。`ts` は条件に遭遇した日時で、タイムゾーンが必要です。`assessed` は失敗の有無を確認したかどうか、任意の `cost_usd` は依頼の総費用です。

```json
{"task_id":"sample-01","issue":"stale-check","ts":"2026-01-03T12:00:00Z","assessed":true,"cost_usd":0.5}
```

```sh
python3 -B evals/decisions/learning.py ~/.codex/rkit/learnings \
  --exposures "$HOME/exposures.jsonl" --issue stale-check --minimum 20 \
  --window 2026-01-01T00:00:00Z 2026-02-01T00:00:00Z 2026-03-01T00:00:00Z
```

開始日時を含み、終了日時を含みません。中央の日時から対策後です。再発率は、確認したミスがある依頼数を同じ条件に遭遇した依頼数で割ります。再試行は重複して数えません。費用は依頼 1 件あたりの平均額を比較し、欠測があれば差額を出しません。

対象なしは `no_exposure`、最低件数に届かない場合や未確認・照合できない記録がある場合は `insufficient_evidence` です。再発率が下がらなければ `review_removal`、下がっても平均費用が上がれば `review_added_cost` と表示します。前後の差だけで因果関係は判断できません。対策の削除や共通プロンプトへの追加は自動で行いません。
