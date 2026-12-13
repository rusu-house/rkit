# evals/

[ハーネスの機能一覧と無人実行の評価](harness-audit/README.md)に、残す機能、削除候補、比較する機能をまとめた。配布物と保存済みの実測値はモデルを呼ばずに再集計できる。

評価項目と再実行に必要なファイルを以下にまとめた。

| ディレクトリ | 評価項目 | 内容 |
|---|---|---|
| [model-impact/](model-impact/README.md) | モデル更新時の指示の効果と責務の整理 | Claude Code・Codex の指示なし・対話・無人の比較、ファイル検査、質問候補・回答量・使用量 |
| [write-doc/](write-doc/) | docs スキルを使って作成した文書の品質 | 依頼 22 ケースと、生成・レビューの実行スクリプト |
| [decisions/](decisions/README.md) | 承認や独立レビューが必要な場面の判断と、レビューエージェントを増やす効果 | 次の行動の選択、既知の不具合と正常例の判定 |
| [orchestration/](orchestration/README.md) | 作業を委譲する基準と 2 つ目のレビューエージェントの役割 | 依頼 4 ケース、作業開始時の計画を比べるスクリプト、観測の記録 |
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

次の 3 つは実際のセッションの指標で、`claude plugin eval` では測れない。トレースと費用を集める方法は未着手である。

- 初回の検査で合格した変更の割合
- レビューの往復回数（フックの導入前後）
- マージした PR 1 本あたりの費用と、人の介入なしで作業した時間
