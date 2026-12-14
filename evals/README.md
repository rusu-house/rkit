# evals/

[ハーネスの機能一覧と無人実行の評価](harness-audit/README.md)に、残す機能、削除候補、比較する機能をまとめた。配布物と保存済みの実測値はモデルを呼ばずに再集計できる。

評価項目と再実行に必要なファイルを以下にまとめた。

| ディレクトリ | 評価項目 | 内容 |
|---|---|---|
| [model-impact/](model-impact/README.md) | モデル更新時の指示の効果と責務の整理 | Claude Code・Codex の指示なし・対話・無人の比較、ファイル検査、質問候補・回答量・使用量 |
| [write-doc/](write-doc/) | docs スキルを使って作成した文書の品質 | 依頼 22 ケースと、生成・レビューの実行スクリプト |
| [decisions/](decisions/README.md) | 承認や独立レビューが必要な場面の判断と、レビューエージェントを増やす効果 | 次の行動の選択、既知の不具合と正常例の判定 |
| [orchestration/](orchestration/README.md) | 作業を委譲する基準と 2 つ目のレビューエージェントの役割 | 依頼 4 ケース、作業開始時の計画を比べるスクリプト、観測の記録、委譲スキルの前後比較 |
| [review-playbook/](review-playbook/README.md) | 初回レビューの文面の違い | 条件と結果だけ。題材と実行スクリプトは元のリポジトリの履歴に依存するので置いていない |

モデルを使うテストは実行のたびに費用がかかるため、CI の対象から外し、手動で実行する。

## docs スキルの評価方法

ケースごとに文書を生成し、Claude と Codex に独立してレビューさせる。

```bash
python3 evals/write-doc/run.py gen <round>
python3 evals/write-doc/run.py gen <round>-baseline --baseline
python3 evals/write-doc/run.py review <round>
python3 evals/write-doc/run.py review <round>-baseline
python3 evals/write-doc/visual.py <round>
```

`--baseline` を指定すると、スキルを使わずに同じ依頼を実行する。スキルを使う場合と使わない場合でラウンド名を分ける。同じ名前で生成すると、前の出力を上書きする。`visual.py` は、HTML で書かれた文書のスクリーンショットを撮って見た目をレビューさせる。結果は `evals/results/write-doc/<round>/` に保存する。Git の追跡対象には含めない。

## claude plugin eval で測る（未着手）

Claude に同じ依頼を出し、プラグインの有無でスコアを比較する。差が出なかったスキルは、コンテキストの使用量に見合う効果があるか見直す。

- ケースは `evals/**/case.yaml`、または `prompt.md` と `graders/*.md` で書く。このディレクトリがデフォルトの保存先なので、マニフェストを変更する必要はない。
- `claude plugin eval .` で全ケースを実行する。プラグインの有無を比較する設定（`--ablation with-without`）が既定である。
- 採点には LLM と決定論的なチェックを併用できる。`tool_used: Skill` の判定で、スキルが実際に起動したかを見られる。
- テンプレートは `claude plugin eval init <name>` か `claude plugin eval init --bare <name>` で作る。
- 実行すると evals/results/ が作られ、そこに結果が出る。`.gitignore` で除外してある。

進める順は次のとおり。

1. ui に画面の修正依頼と無関係な依頼を与え、必要なときだけ起動するかを見る。
2. spec と code-review に、入力例と期待する性質（承認を待つ、根本原因を書くなど）を grader で定義する。
3. 実行コストを踏まえて CI に組み込むかを決める。デフォルトではプラグインあり・なしの条件で各ケースを 3 回ずつ実行する。CI に組み込む場合は `--trust-plugin`・`--max-cost-usd`・`--threshold` を付ける。前回との比較はランナーに無いので、`--json` の結果を突き合わせる仕組みが別に要る。

## 実際のセッションの指標

`rkit session stats --days 7` の `tasks` は、全プロジェクトで期間内に開始した親のないタスクを対象にします。新しい `pr ship` の検査専用セッションは除きます。識別情報のない旧版の記録は含まれる場合があります。

- `first_pass` は必須検査の初回結果がそろい、すべて同一の作業内容で成功した割合です。失敗を確認した場合は、ほかの検査が未実行でも不合格に数えます。
- `correct` は正しいと判定された完了数、`unattended_correct` はそのうち人の介入が 0 回だった件数と、判定に必要な値がそろったタスクに対する割合です。失敗とキャンセルも分母に含めます。`false_completion` は採点済みの完了のうち不正解だった割合です。`observed` はそれぞれの分母で、未採点の完了は正解に数えません。
- `usd_per_success` は失敗分も含む終了タスクの総費用を正解数で割ります。終了分に採点や費用の欠測がある場合と正解なしの場合は `null` です。人件費を含めるかは記録元で統一してください。
- `check_recovery` は失敗または中断した検査を `session continue` で再試行した後、その検査に合格して完了した割合です。`worker_recovery` はワーカー復旧の試行単位で集計し、完成済み報告の再利用とは区別します。

`report_fields` は、ワーカーの最終報告に「確かめたこと」と「未検証」の語があるかを役割ごとに数えます。止めずに記録するだけです。`missing_ratio` はどちらかが欠けた報告の割合です。`unverified` は、報告ごとに「未検証」を含む最初の行とその次の行を、新しい順に最大 10 件並べます。報告を出さずに止まった場合と、この記録を始める前の報告は数えません。

### タスク固有の検証

通常の成功判定には `--prove COMMAND`、バグの再現には `--regression COMMAND`、リファクタリングには `--equivalent COMMAND` を使います。実行する検査は自分で用意し、作業対象から独立させてください。後者 2 種類は編集前に `baseline` が必要です。比較する出力には時刻などの変動値を含めません。

```sh
dir=$(rkit session new '並べ替えの不具合を修正' --regression './test-sort')
rkit session baseline "$dir" -- ./test-sort
```

修正前は想定した不具合だけで終了コード 1、修正後は 0 となる検査を使います。環境の不備は 2 以上で区別します。修正後、プロジェクトで `make check` も必須なら次を実行します。

```sh
rkit session continue "$dir" --check './test-sort' --check 'make check'
rkit session done "$dir" '検査に合格'
rkit session audit "$dir" -- ./independent-test
rkit session metrics "$dir"
```

再開時は明示したコマンドのうち現在の作業内容で合格していないものだけが動きます。中断した検査は再実行されるので、副作用を繰り返しても安全な検査を選びます。検査と採点は現在の権限で実行されます。信頼できるコマンドだけを指定し、引数に秘密情報を含めないでください。

`audit` は完了時の作業内容を別の検査で採点します。終了コードは 0 が正解、1 が不正解、それ以外は判定不能です。実行ファイルや引数の一致は検出しますが、異なるスクリプトが同じテストを呼ぶなど、内容の独立性は検査の作成者が確認します。採点は完了状態を変えません。

`metrics` には実行時間と取得できたワーカーの使用量が表示されます。手元の会話を含む総トークン、介入回数、作業時間、レビュー回数、総費用は外部の実測値がある場合だけ `rkit session metrics --help` のオプションで記録します。値は累計で、加算ではありません。手動の判定より `audit` が優先されます。料金表からの推測や、応答本文の保存は行いません。

### 実行例と継続評価

- [HTTP・DB・差分と性質の検証](acceptance/test_acceptance.py) は `make build` 後、`RKIT_BIN="$PWD/target/release/rkit" python3 -B -m unittest discover -s evals/acceptance` で実行します。Node.js から Playwright が利用でき、Chrome がある場合は `RKIT_BROWSER_TEST=1` も指定すると[ブラウザ操作](acceptance/browser.cjs)を検査します。
- `rkit review assess` の `recommendations` で、変更のリスク、計画の詳しさ、レビューの人数やモデルを増やす目安を確認できます。判定が付かない差分は慎重に扱います。推奨内容によって必須検査や承認条件が変わることはありません。
- [分担の実測と見積もり](orchestration/README.md)で直接作業と並列化の費用対効果を比較します。
- [追加レビューと再発防止策の評価](decisions/learning.md)は匿名集計だけを出力します。プロンプトは自動変更しません。
- [モデル更新時の比較](trials/README.md)は、同じ課題を Bare・Minimal・Full の各条件で採点します。
