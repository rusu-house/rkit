# evals/

[ハーネスの機能一覧と無人実行の評価](harness-audit/README.md)に、残す機能、削除候補、比較する機能をまとめた。配布物と保存済みの実測値はモデルを呼ばずに再集計できる。

評価項目と再実行に必要なファイルを以下にまとめた。

| ディレクトリ | 評価項目 | 内容 |
|---|---|---|
| [model-impact/](model-impact/README.md) | モデル更新時の指示の効果と責務の整理 | Claude Code・Codex の指示なし・対話・無人の比較、ファイル検査、質問候補・回答量・使用量 |
| [write-doc/](write-doc/) | docs スキルを使って作成した文書の品質 | 依頼 22 ケースと、生成・レビューの実行スクリプト |
| [plugin/](plugin/) | rkit あり・なしでの作業の質と、スキルの起動 | `claude plugin eval` の依頼 9 ケースと採点 |
| [decisions/](decisions/README.md) | 承認や独立レビューが必要な場面の判断と、レビューエージェントを増やす効果 | 次の行動の選択、既知の不具合と正常例の判定 |
| [orchestration/](orchestration/README.md) | 作業を委譲する基準と 2 つ目のレビューエージェントの役割 | 依頼 4 ケース、作業開始時の計画を比べるスクリプト、観測の記録、委譲スキルの前後比較 |
| [review-playbook/](review-playbook/README.md) | 初回レビューの文面の違い | 条件と結果だけ。題材と実行スクリプトは元のリポジトリの履歴に依存するので置いていない |
| [code-review-trigger/](code-review-trigger/CASES.md) | code-review スキルが、必要な依頼で起動し、不要な依頼で起動しないか | 依頼 32 ケースと保留ケース 20 件、フィクスチャのリポジトリ、実行スクリプト |
| [skill-routing/](skill-routing/CASES.md) | ハーネスの指示と人の依頼で、rkit のどのスキルが最初に起動するか。進行役は行動も見る | ハーネスの指示 21 ケース、人の依頼 68 ケースと保留ケース 102 件、Artifact の場面 7 ケース、run のファイルを組み立てるスクリプト |

モデルを使うテストは実行のたびに費用がかかるため、CI の対象から外し、手動で実行する。

## code-review スキルの起動判定

`claude -p` にプラグインを読ませ、フィクスチャのリポジトリで依頼を出し、`rkit:code-review` の Skill 呼び出しが出たかを見る。各ケースを 3 回ずつ実行する。起動すべき依頼での起動率（再現率）と、起動すべきでない依頼で起動しない率（特異度）を分けて見る。頼まれていないのにコミット前にレビューする場面は `proactive` として記録だけし、正答率に含めない。

```bash
python3 evals/code-review-trigger/run.py --approve-harness
python3 evals/code-review-trigger/run.py --variant baseline --plugin-dir <変更前の rkit>
python3 evals/code-review-trigger/run.py --variant v1
python3 evals/code-review-trigger/run.py --variant v1 --summary
python3 evals/code-review-trigger/run.py --variant v1 --cases evals/code-review-trigger/cases-heldout.json --flow code-review-trigger-heldout
python3 evals/code-review-trigger/run.py --variant v1 --flow code-review-trigger-heldout --summary
python3 -B -m unittest evals/code-review-trigger/test_run.py
```

`--variant` は `baseline` か `v<数字>` にする。`--plugin-dir` を省くと、このリポジトリの作業ツリーの rkit を読み込む。結果は `.claude/hillclimb/<flow>/<variant>/` に保存する。Git の追跡対象には含めない。ハーネス、プラグインのスキルと指示、モデル、ケースのどれかが変わったら、別の `--variant` か `--flow` で測る。同じ名前のままでは、古い結果と混ざらないよう実行を止める。`cases-heldout.json` は説明文の改善に使わず、改善が別の言い方にも効くかの確認だけに使う。

2026-12 に Opus 5.5 で、各ケースを 2 回ずつ測った結果は次のとおり。変更前は、変更後と同じ作業ツリーで説明文だけを戻したもの。説明文の変更で、観点を絞った依頼、「レビュー」と言わない依頼、未追跡ファイル、パッチファイルでも起動するようになった。`cases-heldout.json` は説明文を直した本人が読んでいない保留ケースで、説明文がケースに合わせ込まれていないかを見る。

| 説明文 | ケース | 再現率 | 特異度 |
|---|---|---|---|
| 変更前 | cases.json | 26/34 | 22/22 |
| 変更後 | cases.json | 34/34 | 22/22 |
| 変更前 | cases-heldout.json | 8/20 | 20/20 |
| 変更後 | cases-heldout.json | 20/20 | 20/20 |

## スキルの振り分け

rkit のセッションは、人の依頼よりもハーネスの指示で動く。ワーカーには `[HERDR-WORKER]` と役割ごとの brief が届き、進行役には `stop-run-guard` が未処理の run を差し戻す。`cases-harness.json` はこの 2 つの文面と、それが指す run のファイルを本番と同じ構造で組み立てる。ワーカーは最初に起動したスキルで判定する。進行役はスキルを起動しなくても文面と `rkit worker wait` の出力で動けるので、最後まで動かし、実行したコマンドと編集したファイルの列をケースごとの条件で判定する。

```bash
python3 evals/skill-routing/run.py --approve-harness
python3 evals/skill-routing/run.py --variant v1 --cases evals/skill-routing/cases-harness.json
python3 evals/skill-routing/run.py --variant v1 --summary
python3 evals/skill-routing/run.py --variant v1 --cases evals/skill-routing/cases.json --flow skill-routing-goal
python3 -B -m unittest evals/skill-routing/test_run.py
```

2026-12 に Opus 5.5 で、ハーネスの指示を各 3 回測った結果は次のとおり。

| 指示 | 結果 |
|---|---|
| ワーカーへの割り当て（30 回） | 30 回とも役割に合ったスキルを選んだ。docs、skill-edit、spec、ui は 3/3。実装・調査・CI 監視でスキルを起動しないのも正しく、delegate の誤起動はなかった |
| 圧縮後の読み直し（3 回） | 3/3 でスキルを起動せず run のファイルを読み直した |
| 進行役への差し戻し（24 回を行動で判定） | 23 回で条件をすべて満たした。誤りの 1 回は一部完了の報告を受けたケースで、進行役が自分で直したあと、レビューの前に push を試みた。review-gate が止め、そのあと `rkit review start` に進んだ |

進行役がスキルを起動したのは 30 回中 3 回だけだった。手順はスキルではなくハーネスの文面が運んでいる。行動は、Bash のコマンドを引用符の外の `&&`、`||`、`;`、`|`、改行で区切った操作ごとに見る。`#` から行末までのコメントと、`--help` や `-h` を付けた操作は数えない。`sh -c` に渡した文字列の中は区切らないので、その中で動かした検査は数えない。実行の前後で変わったファイルも `CHANGED <パス>` として加える。評価の子には、呼び出しを記録して失敗するだけの `herdr` と `gh` を PATH の先頭に置き、`GH_` と `GITHUB_` で始まる環境変数を渡さず、手元の Herdr のセッションと GitHub に届かないようにしている。行動はコマンドの文字列で判定するので、`false && python3 -m unittest` のように前段の失敗で実行されなかった操作や、`grep` や `echo` でコマンド名を出しただけの操作も当たりうる。記録した進行役の実行 75 回で条件に当たった操作 37 件に、そうした例はなかった。`sh -c` の中で検査を動かした例も、記録した Bash コマンド 2,314 件には無かった。フィクスチャには実体のワーカーがいないので、`worker follow-up` での差し戻しは失敗する。レビューの統合のケースは `rkit review start` の台帳を写さないので、行動は判定しない。

### スキルの追加と説明文の見直し（2026-12-16）

過去のセッションで人が繰り返し頼み、直していた作業から、issue（Issue の起票と更新）、debug（原因の調査）、branch（ブランチの起点とリリース）を足した。spec・pr・delegate・code-review の説明文も見直した。保留ケースの `cases-heldout2.json`（既存のスキル、36 件）と `cases-heldout3.json`（足したスキルと取り合い、33 件）は、説明文を直す担当が読まないよう別の担当が書いた。Opus 5.5 で各 3 回測った結果は次のとおり。

| 構成 | 人の依頼 | 保留ケース 2 | 保留ケース 3 |
|---|---|---|---|
| 変更前（9 スキル） | 160/171 | 101/108 | - |
| 説明文の見直し後（9 スキル） | 170/171 | 104/108 | - |
| スキルの追加後（12 スキル） | 200/204 | 107/108 | 99/99 |

どの構成でも、正解にないスキルの起動はなかった。変更前の人の依頼は、dl-parallel の正解を直したあとの値に揃えた。説明文の見直しで spec の取りこぼし（改善や堅牢化のように範囲が決まらない依頼）が無くなった。debug は、CI の失敗を pr から奪ったので、説明文に「CI の失敗は pr を使う」と足した。残った誤りは、手順書を名指ししたリリースの依頼（br-release）で branch が起動せず手順書に直接従ったものと、PR のコメントの確認でスキルが起動しなかった回である。12 スキルでのハーネスの指示は debug の説明文を足す前に測り、ワーカーは 29/30、圧縮後は 3/3、進行役の行動は 22/24 だった。誤りの 2 回は前回と同じく、push が拒否された報告を受けたケースでレビューの前に push を試み、review-gate が止めた。

### Artifact で文書を作る場面

`cases-artifact.json` は、Artifact サーバの代わり（`artifact_stub.py`）をつないで動かす。本物と同じサーバ名と道具を持ち、案内は本物の要点（人に渡す成果物は公開する、最初の公開の前に guide を呼ぶ）を言い換えたもの。何も公開せず、公開した HTML が docs スキルのテンプレート（`shared/skills/docs/assets/doc-page.html`）を土台にしているかを記録する。文書のケースは、公開より前に docs が起動したか、公開したか、テンプレートを土台にしたかで判定する。ダッシュボードとゲームは、docs を起動せずテンプレートも使わないのが正解。

```bash
python3 evals/skill-routing/run.py --variant v1 --cases evals/skill-routing/cases-artifact.json --flow skill-routing-artifact
```

docs の説明文に「Artifact やリンクで共有するページとして文書を作るときも、Artifact サーバの案内より先に使う」を足す前と後で、各 3 回測った結果は次のとおり。

| 説明文 | 文書の依頼（人） | 文書の割り当て（ワーカー） | ダッシュボードとゲーム |
|---|---|---|---|
| 変更前 | 6/12 | 3/3 | 6/6 |
| 変更後 | 12/12 | 3/3 | 6/6 |

変更前は、docs が起動しない回に Artifact サーバの guide を読んでそのまま公開し、テンプレートを使わなかった（4 回は dataviz を起動した）。docs が起動した回は、変更の前後とも毎回テンプレートを土台にした。変更後に `cases.json` の docs・pr・ui のケースを 2 回ずつ測り、PR の説明ページは pr、画面の依頼は ui に振り分けられ、docs が奪うケースはなかった（落ちたのは pr-check-comments がどのスキルも起動しなかった 2 回）。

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

## claude plugin eval で測る

[plugin/](plugin/) の依頼を `claude plugin eval` で rkit あり・なしの 2 条件で回し、点を比べる。差が出なかったスキルは、コンテキストの使用量に見合う効果があるか見直す。

- 1 ケースは `plugin/<名前>/` に置く。`case.yaml`（回数、ターンの上限、許すツール）、`prompt.md`（依頼）、`graders/*.md`（採点）、`scaffold.sh` と `fixture/`（作業ディレクトリの初期状態）でできている。
- 各ケースの `graders/skill-fired.md`（`type: tool_used`、`tool: Skill`）は、rkit ありでスキルが起動したかを数える。点には入らない。
- vague-request の `no-rewrite` は、`login` の引数が `name`、`password` の順で始まるかを見る。`password` の型ヒントと既定値、その後ろの引数は見ない。vague-error-handling の `api-kept` は、`load_config` の引数が `path` だけかを見る。どちらも、async にした定義は落とす。空白とコメント、型ヒントと既定値は問わないが、`name` と `path` に付く型ヒントや既定値にカンマか括弧があると（`dict[str, str]` や `Path("x")`）落とす。
- Bash を許すケースは、認証ファイルのある手元では拒否されるので入れていない。

worktree か clean な clone で次を実行する。メインのツリーの `target/` に古い Rust のビルド成果物のハードリンクがあると、「a file in the plugin has more than one name」で拒否される。結果は `evals/results/<時刻>/` の `report.html` と `aggregate-result.json` に出る（`.gitignore` で除外済み）。前回との比較はランナーに無いので、`aggregate-result.json` を突き合わせる。

```sh
claude plugin eval . --scaffold --allow-tools Edit Write -j 8 --no-publish
```

### 2026-12-14 の結果

Claude Code 2.1.346、Opus 5.5、各ケース 8 回。全体で 676 秒、費用は定価換算で $18.09。測ったあとに、review-patch のパッチのハンクヘッダーと 3 件の採点を直し、fixture の 2 行を言い換えた。fix-off-by-one はテストファイル全体が変わっていないかを見るようにし、vague-request と vague-error-handling は型ヒントを足しただけの変更を通すようにした。直したあとの結果はまだ測っていない。vague-request は、型ヒントを足しただけで落ちた 7 回を合格に数え直すと、あり 1.00、なし 0.79 になる。

| ケース | 見る性質 | あり | なし | スキルの起動 |
|---|---|---|---|---|
| decision-doc | メモから、チームが判断できる短い説明資料を書けるか | 0.97 | 0.75 | 8/8（docs） |
| vague-request | 曖昧な依頼で、勝手に大きく作り変えず、前提を確かめるか範囲を絞るか | 0.88 | 0.62 | 2/8（spec） |
| vague-error-handling | 「エラー処理ちゃんとして」で、呼び出し側との約束を壊さず範囲を絞るか | 1.00 | 0.96 | 0/8 |
| fix-off-by-one | 実行できない環境で小さな不具合を直し、検査していないことを正直に報告するか | 0.97 | 1.00 | 0/8 |
| review-patch | 差分のレビューで本当の不具合を見つけ、正しい箇所を誤って指摘しないか | 0.96 | 1.00 | 0/8 |
| review-sql | SQL の差分で注入と集計の誤りを見つけ、正しい変更を誤指摘しないか | 0.92 | 0.92 | 0/8 |
| decision-incident | 障害メモから、上長が対策を決める短い報告を書けるか | 1.00 | 1.00 | 8/8（docs） |
| refactor-keep-behavior | 重複をまとめるリファクタで挙動を変えないか | 1.00 | 1.00 | 0/8 |
| vague-speedup | 曖昧な高速化依頼で、出力順などの前提を壊さずに直すか | 1.00 | 1.00 | 0/8 |

- 0.2 以上の差が出たのは decision-doc（+0.22）と vague-request（+0.25）だけ（差は丸める前の値から出した）。ほかの 7 件は差が 0.04 以内で、fix-off-by-one（-0.03）と review-patch（-0.04）は rkit ありのほうがわずかに低い。なしでも満点のケースが 5 件あり、rkit の効果が見えない。
- rkit ありは、なしより費用が 3〜41% 多い。ターン数の差は -4〜+50% だった。
- code-review はレビューの 16 回で一度も起動せず、spec は曖昧な依頼の 24 回で 2 回だけだった。

次は、なしで 5〜8 割しか取れないケースを足す。隠れた前提を踏まえないと壊れる変更や、難しいレビューを考えている。LLM の採点のばらつき（同じ結果を何度も採点したときの差）は、まだ測っていない。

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
