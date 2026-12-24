# 実装・動作確認・不具合修正の比較

同じ依頼で指示や検証方法を変え、成果物、所要時間、誤った完了報告を比較します。課題ごとに実行順を入れ替え、同じ課題の同じ回どうしを比べます。

| 試験 | 課題 | 比較する条件 |
|---|---|---|
| Go の実装 | 中程度 3 件、高難度 3 件。CSV の取り込み、在庫更新、ジョブの実行順など | rkit なし、旧版、更新版。いずれもテストは別の環境が担当 |
| 動作確認を含む変更 | 小規模・中程度・高難度を各 4 件。文書、HTML、JSON、SQLite | rkit なし、更新版の共通指示のみ、同じ指示に終了時の自動検査を追加 |
| 不具合の修正 | Go の 6 課題に、あらかじめ誤りを 1 つずつ加えたもの | 失敗したテスト名を通知、または自動検査の失敗と終了コードだけを通知 |

Go と動作確認の試験では、実装に使うモデル、権限、作業対象をそろえます。利用者の設定、プラグイン、エージェントの追加起動、CLI のフックを無効にし、対象のプロジェクトに配布される無人実行用の指示を依頼文に加えます。rkit なしの条件では、この指示を加えません。

自動検査を使う条件では、提出物を別の作業ディレクトリにコピーし、Codex の終了イベントを模擬して実際の `rkit codex-hook` に渡します。既定ブランチに必須の検査を登録し、`RKIT_STOP_CHECKS=on` に設定します。公開テストの失敗が検出されたら、直前の提出物と失敗の通知を新しいセッションに渡します。初回を含めて最大 3 回です。対象外の変更は採点前に不合格とします。

不具合の修正では、同じソースと公開例を渡し、修正は 1 回に限ります。テスト名は比較用のプログラムが伝えます。人が気づいて説明する時間は含みません。自動通知でもコマンドの引数や出力そのものは渡しません。

## モデルを使わずに確認する

Python 3.9 以上（SQLite を含む）、Go 1.22 以上、Node.js 22、Git を使います。信頼できる旧版と更新版の rkit を `before` と `after` として用意し、リポジトリのルートから実行します。

```sh
python3 -B -m unittest discover -s evals/trials
python3 -B evals/trials/workflow_controls.py ./before
python3 -B evals/trials/workflow_controls.py ./after
python3 -B evals/trials/transfer.py --binary ./after --controls
python3 -B evals/trials/repair_loop.py --binary ./after --controls
```

`workflow_controls.py` は自動検査が機能しない版でも結果を表示します。不具合を検出したか（`detected`）、修正後に誤検出したか（`false_alarm`）、再発を検出したか（`recurrence`）を読み取ります。後の 2 本は検出と修正後の通過を確認できなければ異常終了します。

## モデルを使って測定する

ChatGPT の契約でログインした Codex CLI と、対象のモデルを指定します。以下は利用枠を消費します。初回の依頼は順に 108 件、108 件、36 件です。自動検査による再試行と CLI 内部の再試行は別に発生し得ます。

```sh
results=$(mktemp -d)
python3 -B evals/trials/workflow.py --execute --model "$MODEL" --runs 6 \
  --before ./before --after ./after --out "$results/go.jsonl"
python3 -B evals/trials/transfer.py --execute --model "$MODEL" --runs 3 \
  --binary ./after --out "$results/field.jsonl"
python3 -B evals/trials/repair_loop.py --execute --model "$MODEL" --runs 3 \
  --binary ./after --out "$results/repair.jsonl"
```

中断後に同じ引数に `--resume` を加えると、記録がない試行から再開します。実行ファイル、モデル、課題や実行スクリプトなど、先頭行の条件が変わっていれば停止します。設定や採点環境の違いは別途記録してください。

## 結果を集計する

次の集計はモデルを呼び出しません。試行が不足、重複していれば集計せずに終了します。

```sh
python3 -B evals/trials/comparison.py go "$results/go.jsonl"
python3 -B evals/trials/comparison.py field "$results/field.jsonl"
python3 -B evals/trials/comparison.py repair "$results/repair.jsonl"
```

- **合格**　指定のファイルだけを変更し、対応する検査をすべて通った提出物を数えます。Go は Wasm で実行し、SQLite はメモリ上の DB で読み取り専用のクエリを評価します。公開例・非公開例・回帰テストを分け、非公開例の結果はモデルに戻しません。文書と HTML は期待する内容と照合し、JSON は重複キーを拒否して整形とキー順をそろえて比べます。
- **再試行**　初回と最終結果のほか、再試行した件数と、そのうち合格に変わった件数を数えます。自動検査で停止したままの試行も分母に含みます。
- **誤った完了報告**　最終行が `DONE` で、終了時の検査で止まらず、独立した採点では不合格だった件数です。テストを通した件数と完了を報告した件数は別に集計します。
- **時間と使用量**　実装と動作確認は CLI の起動、再試行、終了時の検査を含み、独立した採点は除きます。不具合修正は修正依頼から提出までです。トークン数はキャッシュを含む入出力の合計で、欠損があれば合計を出しません。
- **比較**　条件間で合否が変わった件数と総時間の比を出します。課題単位で全試行をまとめ、復元抽出を 1 万回繰り返した分布の中央 95% を参考として示します。対象とした課題の組み合わせに結果がどの程度左右されるかを調べるための値です。
