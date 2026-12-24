# 分担の判断と、引き継ぎ後の成果を確かめる

分担の案が妥当でも、必要な情報を渡せていなければ作業は進みません。ここでは、分担の判断、記録からの情報の復元、実装の正しさ、調査の根拠を別々に調べます。各試行で新しい Codex セッションを使い、前の会話を参照できない状態にします。

| 試験 | 比較するもの | 確かめること |
|---|---|---|
| `routes` | 共通指示なし、変更前、変更後 | 12 件の依頼で選んだ進め方 |
| `continuity` | 必要な情報を直接渡す、変更前と変更後の `session show` から抜き出して渡す | 計算結果、出典、次の作業がすべて正しいか |
| `code` | 議事録の全文、引き継ぎメモ、変更前と変更後の `progress.md` | 引き継いだ人が仕様を確認し直さずに実装できるか、完了報告とテスト結果が一致するか |
| `evidence` | 共通指示の有無 | 長いログや複数のファイルを調べ、結論と根拠を示せるか |

## モデルを使わずに確かめる

Python 3.9 以上、Git、Go 1.22 以上、Node.js 22 を使います。公開履歴のあるリポジトリで、変更前の `dee25b1` と変更後の `fd3f8ab` をビルドした実行ファイルを `before` と `after` として用意し、リポジトリのルートから実行します。

```sh
python3 -B -m unittest discover -s evals/orchestration
python3 -B evals/orchestration/handoff.py --before ./before --after ./after
python3 -B evals/orchestration/resume_code.py --before ./before --after ./after --controls
```

`handoff.py` は、合意内容と出典を記録した後、進捗だけを更新します。古いリビジョンを指定した更新は拒否され、最新の進捗が保たれることを確認します。`status` と `progress` は、それぞれ記録と進捗ファイルに元の情報が残っているかを表します。`plans` は独立した作業、軽い作業、同じリソースを使う作業などの[分担の見積もり](planning.md)です。

`resume_code.py --controls` では、修正前のコードが不合格、参照実装が合格になることを確かめます。進捗を更新した後、変更前の版では引き継ぎメモが消え、変更後の版では残ることも確認します。この試験はその違いがある 2 つの版を想定しています。

## Codex を使って測る

ChatGPT の契約でログイン済みの Codex CLI を使います。環境変数 `MODEL` にモデル名を指定してください。以下のコマンドでは利用枠を消費します。モデルへの依頼は上から順に 18 回、27 回、27 回、80 回、12 回です。CLI 内部の再試行は含みません。

```sh
results=$(mktemp -d)
suite=evals/orchestration
python3 -B "$suite/routes.py" --execute --model "$MODEL" --repo . --runs 3 \
  --before dee25b1 --after fd3f8ab --out "$results/routes.jsonl"
python3 -B "$suite/continuity.py" --execute --model "$MODEL" --runs 3 --explicit-schema \
  --before ./before --after ./after --out "$results/continuity.jsonl"
python3 -B "$suite/continuity.py" --execute --model "$MODEL" --runs 3 --explicit-schema --revised \
  --before ./before --after ./after --out "$results/revised.jsonl"
python3 -B "$suite/resume_code.py" --execute --model "$MODEL" --runs 4 \
  --before ./before --after ./after --out "$results/code.jsonl"
python3 -B "$suite/evidence.py" --execute --model "$MODEL" --runs 3 \
  --binary ./after --out "$results/evidence.jsonl"
```

各試行は一時ディレクトリで行い、利用者の設定、プラグイン、フック、ほかのエージェントの起動を無効にします。結果には採点に必要な数値や判定を残し、回答本文や生成コードは保存しません。途中で停止した比較は集計できません。`resume_code.py` は、メモと 4 件の実装がそろった組の区切りで停止した場合に限り、同じ引数に `--resume` を加えて再開できます。

## 採点と集計

```sh
for kind in routes continuity code evidence; do
  python3 -B "$suite/compare_results.py" "$kind" "$results/$kind.jsonl"
done
python3 -B "$suite/compare_results.py" continuity "$results/revised.jsonl"
```

- **分担の判断**　共通指示、対話用の指示、分担用スキルをまとめて比較します。1 回の依頼には独立した 6 件の案件を含めます。手段の選択を案件ごとに採点し、理由と確認方法がそろっているかは別に数えます。複数の手段が妥当な場合はどれを選んでも正解です。実際の並列作業や、統合した成果物の品質は測りません。
- **情報の復元**　3 課題について、必要な情報がなければ推測せず `null` を返すように指示します。`--explicit-schema` は出典を文字列で返すよう明記します。`correct` は型を含めて完全一致した件数、`equivalent` は出典だけが要素 1 個の配列でも正しいとした場合の件数です。`--revised` は最新の進捗に訂正と新しい出典を入れ、以前の合意を誤って使わないかを調べます。
- **実装**　請求金額、プラン別の上限、会議室の空き時間、同点の並び順を扱います。1 組につき 1 回、議事録からメモを作らせます。同じメモを記録し、進捗だけを更新した後のファイルを使います。資料以外の条件をそろえ、4 件の実装を別々のセッションに依頼します。既存の型と関数のシグネチャを照合し、Wasm で合計 85 項目をテストします。情報が不足して確認を求めた回答と、完了したと報告しながら不合格だった回答を分けます。
- **調査**　ログは回答中の引用がすべて実在し、原因を示す 3 種類の行を含むかを照合します。コードは設定の優先順位、値の範囲などを確認し、11 ファイルそれぞれで根拠となる行を 1 行以上挙げた場合に合格とします。加えて、回答に含まれるすべてのファイル名と行番号が実在することを確認します。過去の `locations` がない記録では、追加の行番号の実在までは判定していません。

所要時間はモデルへの依頼から結果が返るまでです。引き継ぎ用のファイルの用意や独立した採点は含めません。トークン数はキャッシュ分を含む入出力の合計です。人が説明し直す時間や、実際の費用は分かりません。
