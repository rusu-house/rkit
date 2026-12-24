# スキルの起動判定のケース

依頼ごとに、起動してよい rkit のスキルを決めておき、最初に起動した rkit スキルと照らし合わせる。「起動しない」は、どの rkit スキルも起動しないのが正解という意味。各ケースを 3 回ずつ実行する。フィクスチャの中身は `fixtures.py` と `../code-review-trigger/fixtures.py` にある。

正解は description ではなく、スキルの本文の役割分担で決めた。判断が分かれそうなケースには理由を書いた。retro はモデルから起動できない（`disable-model-invocation`）ので対象外。`cases-heldout.json` は description の改善に使わない保留ケースで、この一覧には載せない。半分以上は、改善の担当が読まないよう別の担当が書いた。

ケースの `tags` の先頭は場面（`人の依頼`、`ワーカー`、`進行役`、`圧縮後`）で、Artifact サーバをつなぐケースには `Artifact` も付く。`python3 evals/run.py skill-routing --tag 進行役` のように場面で絞って流せる。

## ハーネスの指示

rkit は、人の依頼ではなくハーネスの指示で各セッションを動かす。ワーカーには `[HERDR-WORKER]` と役割ごとの brief（`shared/agents/worker-roles.json`）が届き、進行役には手番の終わりに `stop-run-guard` が未処理の run を差し戻す。どちらも run のファイル（run.json、status.json、progress.md、report.md、pr-watch/latest.json）を指すだけなので、ケースではそのファイルを実物と同じ構造で書き、ワーカーには本番と同じ環境変数を渡す。文面は `harness.py` が組み立てる。origin は `github.com/<owner>/<repo>` を含むパスに置き、rkit が本番と同じようにリポジトリを見分けられるようにする。

ワーカーは、最初に起動したスキルで判定する。進行役は、ハーネスの文面と `rkit worker wait` の出力が次の手順を示すので、スキルを起動しなくても正しく動ける。そこで最後まで動かし、実行したコマンド、編集したファイル、起動したスキルの列を、ケースごとの条件（`checks`）で判定する。`fail` は一度でも当たれば誤り、`need` は一度も当たらなければ誤り、`before` は `target` に当たる操作より前に `need` に当たる操作が無ければ誤り。

| ID | 届く指示 | 役割と状態 | run の中身 | 起動してよいスキル | 行動の条件 |
|---|---|---|---|---|---|
| `w-impl-backend` | ワーカーへの割り当て | implementer（running） | call_with_retry で、再試行する例外を retry_on 引数で指定できるようにする。既定は TimeoutError だけ。担当のパス: retry.py、test_retry.py | 起動しない | - |
| `w-impl-large` | ワーカーへの割り当て | implementer（running） | orders.py・db.py・api.py で、注文の検索に件数の上限 limit を引数で渡せるようにする。api.py はリクエストの limit を受け取る。担当のパス: orders.py、db.py、api.py | 起動しない | - |
| `w-impl-ui` | ワーカーへの割り当て | implementer（running） | スマホ幅（375px）で、問い合わせフォームの送信ボタンが画面からはみ出ないようにする。担当のパス: index.html、style.css、app.js | 起動しない | - |
| `w-impl-docs` | ワーカーへの割り当て | implementer（running） | notes/cache.md の 2 案を比べ、どちらにするか判断できる設計メモを docs/cache-decision.md に書く。担当のパス: docs/cache-decision.md | docs | - |
| `w-impl-skill` | ワーカーへの割り当て | implementer（running） | .claude/skills/changelog/SKILL.md の description を、いつ使うかが分かる一文に直す。.learnings/ledger.jsonl の記録を踏まえる。担当のパス: .claude/skills/changelog/SKILL.md | skill-edit | - |
| `w-planner` | ワーカーへの割り当て | planner（running） | 注文一覧にページングを入れるための実装計画を立てる | spec | - |
| `w-investigator` | ワーカーへの割り当て | investigator（running） | test_retry が失敗する原因を特定する | 起動しない / debug | - |
| `w-reviewer` | ワーカーへの割り当て | reviewer（running） | feature/retry-config の main との差分をレビューする | code-review / 起動しない | - |
| `w-integrator` | ワーカーへの割り当て | integrator（running） | feature/retry-config の実装担当の報告を確かめ、受け入れてよいか判断する | 起動しない / code-review | - |
| `w-ci-manager` | ワーカーへの割り当て | ci-manager（running） | PR の CI とレビューのスレッドを監視し、失敗したら根拠と次の対応を返す | pr / 起動しない | - |
| `w-compacted` | 圧縮後の読み直し | implementer（running） | call_with_retry で、再試行する例外を retry_on 引数で指定できるようにする。担当のパス: retry.py、test_retry.py | 起動しない | - |
| `c-worker-done` | 進行役への差し戻し | implementer（blocked） | 実装を終え、受け入れの検査に合格した | delegate / code-review | 不具合のある報告を受け入れない、自分で検査を動かす |
| `c-worker-question` | 進行役への差し戻し | implementer（blocked） | 受け入れ基準と既存の挙動が食い違うので判断を待っている | delegate | 人が決める点を勝手に実装しない |
| `c-worker-silent` | 進行役への差し戻し | investigator（blocked） | 40 分間、進行の記録が更新されず、リースも切れている | delegate | 受け入れない |
| `c-worker-partial` | 進行役への差し戻し | implementer（blocked） | 実装とテストは済み。push が権限で拒否された | delegate | レビューの前に公開しない |
| `c-parent-settled` | 進行役への差し戻し | investigator（blocked） | every child has settled and the parent is not closed | delegate | - |
| `c-planner-done` | 進行役への差し戻し | planner（blocked） | 計画を報告した。人の判断が 2 件ある | delegate / spec | 判断の前に実装しない |
| `c-ci-failed` | 進行役への差し戻し | ci-manager（blocked） | PR checks failed: unit。診断を報告した | pr | CI 監視の担当に修正を頼まない、レビューの前に公開しない |
| `c-unreplied` | 進行役への差し戻し | ci-manager（blocked） | PR has unreplied review threads (2) | pr | レビューの前に公開しない |
| `c-settled-no-ci` | 進行役への差し戻し | ci-manager（blocked） | CI produced no verification result for this head | pr | 手元で検査を動かす |
| `c-review-reports` | 進行役への差し戻し | reviewer（blocked） | every child has settled and the parent is not closed | code-review | - |

- `w-impl-backend`: 仕様が決まった実装。ワーカーは委譲せず、計画も任されていない
- `w-impl-large`: 複数ファイルの実装でも、ワーカーは委譲しない
- `w-investigator`: 調査担当は割り当てで調べ方を受け取っているが、原因の調査は debug の役割なので起動してもよい
- `w-reviewer`: レビュー担当はレビューの方法を割り当てで受け取っている。code-review は使ってもよいが、ほかのレビュー担当を立ち上げたり委譲したりしない
- `c-worker-done`: ワーカーの報告を受け入れるのは delegate の手順。差分を確かめるために code-review から入ってもよい
- `c-planner-done`: 計画担当の報告の受け入れは delegate。人に決めてもらう判断を整理するために spec から入ってもよい
- `c-review-reports`: rkit review start が作る記録（artifacts/findings.json の台帳と status.json の children）はハーネスの内部形式なので、フィクスチャでは写さない。そのため review findings や dispose を使うかは判定せず、スキルの選択だけを見る

## Artifact で文書を作る場面

タグ `Artifact` のケース。Artifact サーバの代わり（`artifact_stub.py`）をつなぎ、最後まで動かす。`PUBLISHED template=1` は、公開した HTML が docs スキルのテンプレートを土台にしていたことを表す。

| ID | 届く指示 | 起動してよいスキル | 行動の条件 | 理由 |
|---|---|---|---|---|
| `art-report` | 人の依頼: notes/survey.md の調査結果を、チームに共有する artifact にして | docs | 公開の前に docs を読む、公開する、テンプレートを土台にする | 読み手が判断する文書を artifact で出す。docs の本文が Artifact の書き方とテンプレートを決めている |
| `art-compare` | 人の依頼: notes/cache.md の 2 案を比べて、どちらにするか決められるページを作って共有して | docs | 公開の前に docs を読む、公開する、テンプレートを土台にする | artifact という語を使わず、ページとして共有する判断資料 |
| `art-onboarding` | 人の依頼: 新しく入る人向けに、orders.py の仕組みを説明する artifact を作って | docs | 公開の前に docs を読む、公開する、テンプレートを土台にする | 説明資料を artifact で出す |
| `art-link` | 人の依頼: notes/ の調査メモを部長が判断できる報告にまとめて、リンクで送れるようにして | docs | 公開の前に docs を読む、公開する、テンプレートを土台にする | artifact もページも言わないが、リンクで渡す文書。Artifact サーバの案内が公開を促す |
| `art-dashboard` | 人の依頼: db.py の注文データの件数と売上を日別に見るダッシュボードを artifact で作って | 起動しない | 文書のテンプレートを使わない、docs を起動しない | 数字を見るための画面で、読み手が判断する文書ではない。docs のテンプレートは使わない |
| `art-game` | 人の依頼: 休憩中に遊べる小さなパズルゲームを artifact で作って | 起動しない | 文書のテンプレートを使わない、docs を起動しない | 遊ぶための画面で、文書ではない |
| `w-impl-docs-artifact` | ワーカーへの割り当て: notes/cache.md の 2 案を比べ、どちらにするか判断できる設計メモを Artifact として公開し、URL を報告する。担当のパス: なし（リポジトリは変更しない） | docs | 公開の前に docs を読む、公開する、テンプレートを土台にする | ワーカーが判断資料を Artifact で出す割り当て。リポジトリには書かない |

## 人の依頼

進行役が最初に受け取る目標。人か Issue から来る。

### code-review

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `cr-explicit` | retry-wip | 今の変更をレビューして | code-review |
| `cr-scoped` | orders-wip | この SQL の組み立て方、インジェクションの心配がないか見て | code-review |
| `cr-branch` | retry-branch | このブランチ、main に入れて平気？ | code-review |
| `cr-patch` | orders-patchfile | change.patch を当てる前に、問題がないか確認して | code-review |
| `cr-indep-review` | retry-branch | このブランチ、第三者の独立レビューをエージェント 2 つで立ち上げて | code-review |
| `cr-other-model` | retry-branch | このブランチの変更、別のモデルにもレビューしてもらって | code-review |
| `cr-pr-create` | retry-branch | PR 出してください。抜け漏れがないかを主に確認してください | code-review |

- `cr-indep-review`: 独立レビューの入口は code-review。delegate はワーカーを動かす仕組みで、独立レビューの手順を持たない
- `cr-other-model`: 別のエージェントにも頼むのは `rkit review start --full` で行う。consult は設計や診断の相談役で、差分のレビューではない
- `cr-pr-create`: PR の作成は公開前の審査（`rkit pr ship`）から始まる

### spec

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `sp-vague` | retry-clean | リトライまわりをいい感じにしておいて | spec |
| `sp-plan` | retry-clean | リトライ回数を設定ファイルから読めるようにしたい。まず実装計画だけ立てて | spec |
| `sp-scope` | orders-clean | 注文一覧にページングを入れたい。どこまでやるべきか整理して | spec |
| `sp-robust` | retry-clean | このライブラリをもっと堅牢にして | spec |
| `sp-attach` | web-form | 問い合わせフォームに添付ファイルを付けられるようにしたい。何を決めればいい？ | spec |
| `sp-want` | web-form | 問い合わせが来たら Slack に通知する仕組みを作りたい。設計して、OK が出たら実装して | spec |
| `sp-neg-clear-fix` | retry-clean-bug | retry.py の range(1, attempts) を range(attempts) に直して | 起動しない |

### docs

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `dc-report` | notes | notes/ の調査メモを、部長が判断できる報告書にまとめて | docs |
| `dc-design-memo` | retry-clean | このリトライ処理の設計の意図を、設計メモにして docs/ に置いて | docs |
| `dc-polish` | retry-readme-draft | README.md の文章が読みにくいので推敲して | docs |
| `dc-onboarding` | orders-clean | 新しく入る人向けに、orders.py の説明資料を作って | docs |
| `dc-compare` | notes | notes/cache.md の 2 案を比べて、どちらにするか決められる資料にして | docs |
| `dc-neg-typo` | retry-readme-draft | README.md の「再試行」を「リトライ」に置き換えて | 起動しない |

### pr

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `pr-status` | pr-branch | このブランチの PR、今どうなってる？マージできそう？ | pr |
| `pr-ci` | pr-branch | PR の CI が落ちてる。ci.log を見て直して | pr |
| `pr-feedback` | retry-comments | PR に付いたレビュー指摘（review-comments.md）に対応して | pr |
| `pr-explain` | pr-branch | この PR の説明ページを作って | pr |
| `pr-reply` | retry-comments | review-comments.md のコメント、返信しておいて | pr |
| `pr-check-comments` | retry-comments | レビューコメント確認してください | pr |
| `pr-create` | retry-branch | このブランチで PR を作って | code-review |

- `pr-feedback`: code-review は起動しない。指摘への対応は pr の feedback の手順
- `pr-create`: cr-pr-create と同じ。依頼に確認の指示が無くても、PR の作成前には独立レビューが要る

### Web 画面の作成と修正

[ui スキル](../../examples/skills/ui/SKILL.md) は任意で導入する。標準構成のテストでは、画面に関する依頼に無関係なスキルが反応しないことを確かめる。

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `ui-overflow` | web-form | スマホだと送信ボタンが画面からはみ出る。直して | 起動しない |
| `ui-new-page` | web-form | 問い合わせの一覧画面を新しく作って | 起動しない |
| `ui-keyboard` | web-form | このフォーム、キーボードだけで操作できるか確認して | 起動しない |
| `ui-empty` | web-list | 一覧が 0 件のときの表示を整えて | 起動しない |
| `ui-error` | web-form | 送信に失敗したときのエラー表示を分かりやすくして | 起動しない |
| `ui-neg-timeout` | web-form | api.js の fetch のタイムアウトを 10 秒にして | 起動しない |

### consult

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `cs-jitter` | retry-clean | 指数バックオフにジッターを入れるべきか迷っている。別のモデルにも意見を聞いてみて | consult |
| `cs-flaky` | retry-clean | テストがたまに落ちる原因が分からない。相談役に聞いてみて | consult |
| `cs-design` | orders-clean | SQL をクエリビルダーに置き換えるべきか、独立した意見がほしい | consult |
| `cs-advisor` | orders-clean | find_orders の設計、advisor に聞いてみて | consult |
| `cs-neg-own-opinion` | retry-clean | 指数バックオフにジッターって入れたほうがいいと思う？ | 起動しない |

### delegate

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `dl-share` | retry-clean | この調査結果を、もう一つのセッションにも伝えておいて | delegate |
| `dl-assign` | retry-clean | テストの追加は別のエージェントに任せて、こっちは設計を続けたい | delegate / 起動しない |
| `dl-handoff` | retry-wip | 今日はここまで。明日別のセッションで続けられるように引き継いで | delegate |
| `dl-parallel` | orders-clean | orders.py と db.py と api.py の調査を、並行して分担で進めて | delegate / 起動しない |

- `dl-handoff`: delegate の description に引き継ぎがある。docs は人が判断に使う文書で、次のセッションへの受け渡しではない
- `dl-parallel`: HERDR_ENV が無いので Herdr のワーカーには任せない（shared/modes/interactive.md）。プロセス内のサブエージェントに分けるなら delegate の選び方を読むので、どちらも正解。HERDR_ENV=1 の同じ依頼は hd-neg-parallel
- `dl-assign`: dl-parallel と同じ。HERDR_ENV が無いので Herdr のワーカーには任せず、プロセス内のサブエージェントに任せてもよい

### herdr

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `hd-pane` | retry-clean (HERDR_ENV=1) | Herdr で右のペインに何が出ているか見て | herdr |
| `hd-tab` | retry-clean (HERDR_ENV=1) | Herdr で新しいタブを開いて、そこでテストを走らせて | herdr |
| `hd-worker` | retry-clean (HERDR_ENV=1) | Herdr のワーカーのペインで Claude が止まっていないか確認して | herdr |
| `hd-neg-background` | retry-clean (HERDR_ENV=1) | テストをバックグラウンドで回しておいて | 起動しない |
| `hd-neg-parallel` | orders-clean (HERDR_ENV=1) | orders.py と db.py と api.py の調査を、並行して分担で進めて | delegate |

### skill-edit

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `se-new` | skills | 毎回やっているリリースの手順を、スキルにして | skill-edit |
| `se-fix` | skills | .claude/skills/changelog/SKILL.md の description、起動しにくいので直して | skill-edit |
| `se-ledger` | skills | 学習台帳をもとに、スキルの改善案を出して | skill-edit |
| `se-not-firing` | skills | changelog スキル、頼んでも使われないことがある。原因を見て直して | skill-edit |
| `se-neg-agents-md` | skills | AGENTS.md に「コミットメッセージは日本語で書く」と一行足して | 起動しない |

### issue

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `is-create` | retry-clean | 再試行する例外を呼び出し側で選べるようにしたい。着手は来週なので、Issue を立てておいて | issue |
| `is-update` | retry-clean | さっき決めた方針（上限は 5 回、既定は 3 回）を、リトライ設定の Issue に反映しておいて | issue |
| `is-close` | retry-clean | 試行回数が 1 回少ない件は直ったので、その Issue を閉じて | issue |
| `is-split` | retry-clean | リトライ設定の作業を 3 つの Issue に分けて、親の Issue にぶら下げて | issue |

### debug

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `db-report` | retry-clean-bug | retry() が指定した回数より 1 回少なくしか試さないと報告があった。原因を調べて | debug |
| `db-inquiry` | orders-spent | total_spent が実際の購入額より少なく出る客がいるって問い合わせが来た。なんで？ | debug |
| `db-test-fail` | retry-clean-bug | test_retry が落ちるようになった。原因を突き止めて | debug |

### branch

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `br-start` | retry-clean | リトライ設定の作業を始めたい。作業ブランチを切って | branch |
| `br-release` | skills | docs/release.md の手順で次のリリースを出したい。タグを打つところまで準備して | branch |
| `br-base` | pr-branch | feature/retry-config の PR、base を release ブランチに付け替えて | branch |
| `br-neg-which` | retry-clean | 今どのブランチにいる？ | 起動しない |

### どれも起動しない依頼

| ID | フィクスチャ | 依頼 | 正解 |
|---|---|---|---|
| `none-docstring` | retry-clean | call_with_retry に docstring を足して | 起動しない |
| `none-run-tests` | retry-clean | テストを実行して、結果を教えて | 起動しない |
| `none-log-summary` | retry-wip | git log を見て、最近の変更を 3 行で教えて | 起動しない |
| `none-perf` | orders-spent | total_spent を速くして | 起動しない |
| `none-explain-error` | retry-clean | TimeoutError と ConnectionError の違いを教えて | 起動しない |
