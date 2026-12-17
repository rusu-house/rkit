---
name: retro
description: 作業を振り返って運用ミスを学習台帳に残す。引数があればその一件だけ記録する。
disable-model-invocation: true
---

# retro（振り返りと記録）

## リポジトリで再発した問題（Memory）

1. `rkit memory candidates` の signals とレビュー指摘は未確認。原文、コマンド、秘密を転記したり外部へ送ったりしない。手元の再現テストや履歴と照合できない場合は見送る。再現できる失敗には回帰テストを優先する。テストや lint で防げない見落としが 2 件以上の PR で出ていれば、`REVIEW.md` に足す一行を提案する。もう起きない問題や、検査で止まるようになった問題の行は、消す提案をする。
2. 候補の時刻・種類・位置（index は行または指摘の通し番号）と根拠を手元で照合し、`rkit memory catalog` に該当する対策があれば `rkit memory retro --candidate HASH --issue compatibility --task-id TASK --evidence test` で確認済みにする。根拠は test、history、reproduction から選ぶ。先に `rkit memory export` で該当する遭遇を確認する。自動記録済みなら TASK に `hash:<出力のtask_id>` を指定し、同じ依頼の再試行や別の出所にも同じ ID を使う。対応が不明なら保留する。下の個人台帳に重ねて記録しない。
3. 該当するすべての依頼を、成功も含め `rkit memory observe --issue compatibility --task-id TASK --outcome pass --seconds 45` で記録する。失敗は確認後に incident、未確認は pending。所要時間が不明なら省略する。
4. 適用は利用者が端末で承認した場合だけ。エージェントは承認を代行しない。`rkit memory approve --issue compatibility --failure legacy` か、条件を `--path FILE` に置き換えて登録する。`rkit memory recall` は差分に一致する対策を返す。失敗時は一致する場合だけ `--failure legacy` を指定。定型 ID をモデルに渡す場合だけ、利用者が approve に `--agent` を付けて別途承認する。無効化は disable、削除は delete。リポジトリの経験を個人設定に移さない。

## 個人の振り返り

ほかの作業にも共通する手順上のミスだけを扱う。たとえば「使用前に型定義を確認する」は記録し、個々の API の仕様は記録しない。秘密情報や個人情報は含めない。

`/retro <内容>` は指定された一件だけを扱う。同じ依頼内の重複を除き、下記の書式で `trigger` を `self-noticed` として追記し、作業に戻る。シグナルは移動しない。

## 引数なしで振り返る

1. `~/.claude/learnings/signals.jsonl` があれば読み、次の 2 種類を対象にする。それ以外のリポジトリの行は読まない・触らない。
   - **このセッションの行**: `session` が一致するもの。
   - **このリポジトリの他セッションの行**: `cwd` が今のリポジトリ（`git rev-parse --show-toplevel`。git 管理外なら今のディレクトリ）の配下にあるもの。SessionStart のナッジが「このリポジトリで N 件」と数えているのはこの範囲。

   signals は低精度ヒントであって確定情報ではない。特に他セッションの行はそのときの会話が手元に無いので、**記録する前に `command` と `output_tail`（訂正なら `excerpt`）を読み、今のリポジトリのコードや履歴と突き合わせて本物の運用ミスかを確かめる**。環境の一時的な失敗、作業中の意図的な赤（TDD の最初の失敗など）、何が起きたか読み取れないものは記録しない。`category` の無い行は旧規則で記録されたもので誤検知が多い。
2. ほかの作業にも共通する手順上のミスを抽出する。1〜2 件で十分。無ければ「なし」と述べ、手順 5 へ進む（無理に作らない。確認済みの行のアーカイブは省かない）。
3. 同じ依頼で同じ原因の再試行は一件にまとめる。対策後に別の依頼で再発したら、以前の `"addressed":true` を残し、新しい行に対策の識別子を `recurrence_of` として添える。
4. 各ミスを次の JSON 形式で 1 行ずつ `~/.claude/learnings/ledger.jsonl` に追記する（ディレクトリが無ければ作成）。`ts` は **タイムゾーン付き ISO 8601（UTC 推奨）**。

```json
{"ts":"2026-06-03T12:34:56+00:00","task":"<作業 1行>","mistake":"<間違えた操作>","correct":"<正しい手順>","category":"git|testing|build|config|tooling|api-usage|fs|other","trigger":"user-correction|test-failure|self-noticed","avoidable_by":"<checklist行 or 既存skill名 or 'new-skill'>","skill":"<既存skill名 or null>","addressed":false}
```

5. 手順 1 の対象として目を通した行は、学習台帳に記録したかどうかにかかわらず `signals.jsonl` から `signals-archive.jsonl` へ**移す**（削除しない。アーカイブに追記してから元のファイルから取り除く）。記録しなかった行も、判定を終えたものを残すと次回の通知で同じ件数が出続ける。アーカイブに残るので、後から `/skill-edit propose` が補助的に読み直せる。ほかのリポジトリの行は動かさない。14 日より古い行は SessionStart の件数に数えられないため、リポジトリを問わずアーカイブへ移してよい。`signals.jsonl` はフックが随時追記するので、書き換えは最後に一度、読み込んだら間を空けずに置き換える。
6. 追記した件数とカテゴリ、アーカイブへ移した signals の件数（このセッション分／このリポジトリの他セッション分）を 1 行で報告する。
