# Rusu Kit

Rusu Kit（`rkit`）は、開発の目的と理由、守るべき制約、完了条件をエージェント間で引き継ぐためのツールです。

人が手順を指定した部分はそのとおりに進めます。ほかの部分では、エージェントが調査の進め方や分担を選び、途中で前提が変われば見直せます。過去の調査結果や提案も判断材料として渡せます。

プロジェクトで必要な検査やレビューは共通です。rkit は検査結果をコマンドごとに保存し、作業ツリーが変わると再検証を求めます。

## インストール

macOS と Linux に対応しています。Git と、ログイン済みの Codex、Claude Code、Pi のいずれかが必要です。役割に応じて複数のエージェントを組み合わせることもできます。

[GitHub Releases](https://github.com/rusu-house/rkit/releases/latest) から、お使いの環境に合う実行ファイルと同名の `.sha256` ファイルをダウンロードします。

**v1.0.1 をお使いの方へ**　初版は v0.1.0 の予定でしたが、v1.0.1 として公開しました。次の版は v0.1.1 です。番号が小さくなるため、初回の切り替えには [v1.0.1 からの移行手順](#v101-からの移行) を使ってください。

### 画面で連携先を選ぶ

インストール済みなら、作業する場所で **`rkit`** を実行します。連携先の選択だけを開くには `rkit tui` を使います。新規の方は、下の手順でダウンロードしたファイルのチェックサムを照合して実行権限を付けた後、`"./$file" tui` からも始められます。画面では `PATH` 上の実行ファイルを探します。エージェントの起動やログイン確認は行いません。

| 範囲 | 変更するもの |
| --- | --- |
| このディレクトリ（初期選択） | 指示とスキルだけ。Claude Code は `CLAUDE.md` と `.claude/skills/`、Codex と Pi は共通の `AGENTS.md` と `.agents/skills/` を使います。共通ファイルは片方だけ選んでも両方から読めます。 |
| ユーザー全体 | 本体と選択先の連携を追加・更新します。対応するフックも対象です。未選択の連携は解除しません。初めてのインストールで設定がなければ、最初に選択したエージェントを起動と各役割に使います。 |

1. **← →** で範囲を切り替えます。`d` でフォルダ選択を開き、**↑ ↓** で選択、**→** で開き、**←** で親へ移動します。「ここを使う」で Enter を押します。
2. **↑ ↓** で連携先に移動し、**Space** で選択します。複数選択できます。
3. **Enter** で変更一覧を開きます。**←** で戻り、**y** で反映、**q** で中止します。ユーザー全体に反映する前に実行中のエージェントと PR 監視を止めてください。

`rkit tui --dir ./project` で対象を固定できます。`--dry-run` を付けると確認だけになります。端末以外では `rkit tui --dry-run` で検出結果を表示します。ディレクトリ指定では既存のユーザー連携や起動設定は変わりません。更新時は管理範囲外の指示を残し、元のファイルを隣にバックアップします。共有前に差分とバックアップを確認してください。

<details>
<summary>インストール手順（設定ファイルで指定する場合）</summary>

| OS | arm64 | x86_64 |
| --- | --- | --- |
| macOS | `rkit-macos-aarch64` | `rkit-macos-x86_64` |
| Linux | `rkit-linux-aarch64` | `rkit-linux-x86_64` |

[設定例](#設定)から使いたい構成を選び、JSON ファイルを `~/.config/rkit/rkit.local.json` に保存します。保存先のディレクトリがなければ `mkdir -p ~/.config/rkit` で作成します。既存の設定は上書きしないでください。

`type -a rkit` で同名のコマンドがないか確認します。ダウンロード先で、環境に合わせて `file` を変更して実行します。以下は Apple Silicon の例です。

```sh
file=rkit-macos-aarch64
config="$HOME/.config/rkit/rkit.local.json"
test "$(shasum -a 256 "$file" | cut -d ' ' -f 1)" = "$(cat "$file.sha256")" &&
  chmod +x "$file" &&
  "./$file" setup --config "$config" --dry-run
```

チェックサムが一致し、表示された変更内容に問題がなければ、同じ端末で次を実行します。

```sh
"./$file" setup --config "$config"
export PATH="$HOME/.local/bin:$PATH"
```

次回以降も使えるように、シェルの設定ファイルにも上の `export` を追加してください。

</details>

<details>
<summary>ソースからビルドする場合</summary>

Go 1.22 以上が必要です。以下は Codex だけを使う新規インストールの例です。

```sh
git clone https://github.com/rusu-house/rkit.git
cd rkit
cp -n examples/codex.json rkit.local.json
./install.sh --dry-run
```

変更内容を確認してから `./install.sh` を実行し、`~/.local/bin` を `PATH` に追加します。

</details>

## 使い方

対話端末で `rkit` を実行すると画面が開きます。設定したエージェントが見つかれば、先頭の「起動」で **Enter** を押すとすぐに作業を始められます。**↓** で連携先の選択に移ります。

画面を開かずに起動するには `rkit launch` を使います。引数を付けた起動と、標準入力または標準出力をリダイレクトした引数なしの起動は従来どおりです。

| コマンド | できること |
| --- | --- |
| `rkit tui` | 検出したエージェントと連携する範囲を選ぶ |
| `rkit resume ID` | エージェントのセッション ID を指定して、以前の会話を再開する |
| `rkit session` | 会話をまたいで残る、未完了の作業記録を一覧する |
| `rkit session show DIR` | `rkit session new` が返したディレクトリで、作業の進み具合を確認する |
| `rkit session brief` | 当初の依頼を読み返す。`--current` で現在の検査結果も見る |
| `rkit session checkpoint` | 作業を引き継ぐときに、確認した事実や判断の根拠を残す |
| `rkit session continue` | 指定したテストやビルドのうち、まだ成功していないものを実行する |
| `rkit worker plan` | [分担した場合の所要時間](evals/orchestration/planning.md)を見積もる。エージェントは起動しません |
| `rkit review start` | コミットした変更の独立レビューを依頼する（文書だけの変更は自己確認になる場合があります） |
| `rkit pr ship` | プロジェクトのテストやビルドと独立レビューを実行する。PR は作成しません |
| `rkit --help` | コマンド一覧を見る |

レビューにはモデルの利用料がかかる場合があります。`rkit pr ship` は `origin/main` を取り込んだ作業ブランチで使います。実行条件や公開方法は `rkit pr ship --help` で確認できます。

### 会話を再開する

Codex の `codex resume ID` や Claude Code の `claude --resume ID` に相当するのが `rkit resume ID` です。元の会話で使ったエージェントが起動設定と違う場合は `rkit resume ID --agent codex` や `rkit resume ID --agent claude` と指定します。

別の会話で作業を引き継ぐときは、`rkit session` で作業記録を探します。会話の ID（`session_id`）が変わっても、作業記録の ID（`run_id`）は変わりません。

### 目的と判断の根拠を引き継ぐ

普段は目的を自分の言葉で伝えれば、指定のない進め方は AI が選びます。引き継ぎが必要な場合は、次のように依頼を記録できます。ここでは個人向けの計算を変えず、調査の順序は担当に任せます。

```sh
dir=$(rkit session new '法人の注文で割引後に四捨五入する' \
  --why '画面の合計と請求書の金額を一致させるため' \
  --constraint '個人向けの計算は変えない' \
  --background '割引後が100.5円のとき画面は100円、請求書は101円' \
  --suggestion '割引と丸めの順序から調べるとよい' \
  --acceptance 'この例で画面にも101円と表示される' \
  --check 'make unit')
rkit session brief "$dir"
```

目的だけでも始められます。理由は分かるときに書き、制約、背景、提案、完了条件は複数指定できます。作成時の依頼は保存され、`worker exec` や Herdr で担当に渡ります。秘密情報は含めないでください。

指定の手順は `--constraint` に、別の方法を選んでもよい案は `--suggestion` に書きます。これらの文章や `worker exec --from` で渡す前の担当の報告で、操作権限や登録した検査は変わりません。

再開時は元の作業ディレクトリで `rkit session brief "$dir" --current` を実行します。検査を実行せず、当初の依頼を `task` に、登録した検査があればその時点の結果を `verification` に返します。合格後にファイルを編集すると、記録の番号が同じでも結果は `stale` になります。

`verification.ready` が示すのは必須の検査がすべて通ったかどうかです。この例では `rkit session verify "$dir" -- make unit` で検査し、画面の表示も確かめてから完了を記録します。

<details>
<summary>中断したテストやビルドを再開する</summary>

この README では、作業中のプロジェクトで実行するテストやビルド、lint などをまとめて「検査」と呼びます。単体テストと結合テストを別々に実行できる場合は、次のようにコマンドを分けて登録します。

```sh
dir=$(rkit session new '注文金額の計算を修正する' --check 'make unit' --check 'make integration')
rkit session continue "$dir" --check 'make unit' --check 'make integration'
```

単体テストに合格したあとで中断したら、同じ作業ディレクトリで 2 行目をもう一度実行します。作業ツリーの状態が同じなら、結合テストから再開します。

rkit は HEAD、インデックス、追跡中のファイル、Git の無視対象を除く未追跡ファイルを照合します。README だけを編集した場合も、単体テストからやり直します。

再開の単位はコマンドです。両方のテストをまとめて `make check` として登録した場合、途中で失敗すると `make check` 全体を再実行します。

テストが短時間で終わる場合や、残りのテストが分かっている場合は、直接実行するほうが速いこともあります。[再開時間の比較と実行例](evals/harness-audit/README.md)も参照してください。

実行するコマンドは毎回 `--check` で指定します。`rkit session verify "$dir"` で検査結果を確認できます。環境変数や Git の無視対象のファイルを変えた場合は自動で検出できないため、`rkit session verify "$dir" -- make unit` のように該当する検査を実行し直してください。

</details>

<details>
<summary>調査結果を次の担当者に引き継ぐ</summary>

たとえば、請求金額の端数処理について、合意した仕様と確認に使った請求書の例を記録します。

```sh
dir=$(rkit session new '請求金額の端数処理を修正する')
rkit session checkpoint "$dir" --state running --actor coordinator \
  --summary '経理に端数処理を確認した' \
  --done '請求書と一致させるため、法人の注文は割引後に四捨五入する' \
  --evidence '請求書 B7 では割引後の 100.5 円を 101 円で請求' \
  --next-action '個人の注文に影響がないか確かめる'
rkit session show "$dir"
```

`session show` で現在の進捗と、`last_checkpoint` にある直近のメモを確認できます。進捗だけを更新してもメモは残ります。結果や根拠を書き直すと、メモ全体が置き換わります。複数人で更新する場合は、読み取った `revision` を `--expected-revision` で指定すると、ほかの人の更新を上書きせずに済みます。

メモは記録した時点の情報です。検査に合格したと記入しても、必須の検査を省略することはできません。

</details>

## 設定

[Codex のみ](examples/codex.json) · [Claude Code のみ](examples/claude.json) · [Codex と Claude Code](examples/mixed.json) · [Pi](examples/pi.json)

<details>
<summary>Pi で起動・委譲する（Pi 1.10.0 で確認）</summary>

`rkit launch --agent pi` で起動します。設定例を使うと `rkit resume ID` で Pi の会話を再開できます。`"orchestrator": {"agent":"pi","model":"provider/model-id","effort":"high"}` のようにモデルと推論レベルを指定できます。`setup --agent pi` は Pi の設定ディレクトリ（既定は `~/.pi/agent`）に `AGENTS.md` とスキルを配置します。

```sh
dir=$(rkit session new 'go.mod のモジュール名を行番号付きで報告する')
rkit worker exec "$dir" --kind pi --role investigator
```

子エージェントはコミット済みのコピーを使います。Pi 内蔵のツールや拡張を無効にし、ファイル操作は rkit が仲介します。調査役は一覧とテキストの読み取り、実装役は既存ディレクトリへのファイル作成・置換もできます。応答は最大 20 回、読み取りは 1 ファイル 128 KiB までです。テストは親が実行してください。独立レビューは渡された差分、相談は質問に含めた情報をもとに回答します。差分が 96 KiB を超える場合など、完全な差分を渡せないときはレビューを開始しません。

設定例は他のエージェントの設定を変更しないよう全役割を Pi に固定しています。Pi の対話セッションには rkit の操作制御フックは入りません。Herdr 経由の子エージェントや CI 監視には Codex または Claude Code を使ってください。
</details>

インストール後も指定した設定ファイルを参照します。現在の設定は `rkit config` で確認できます。

別の実行環境に指示を渡すときは、`rkit setup` で出力先を指定して `--mode autonomous` を付けると、無人実行用の指示を書き出せます。権限や判断材料が不足する作業だけを保留し、理由と再開に必要な情報を呼び出し元に返すよう指示します。出力先の指定方法は `rkit setup --help` で確認できます。

<details>
<summary>プロジェクト共通の検査</summary>

プロジェクト共通の検査は、既定ブランチの `.rkit/verification.json` に設定します。以下は、作業中のプロジェクトで `make check` が成功することをタスクの完了条件に加える例です。実際に使っているテストやビルドのコマンドに置き換えてください。

```json
{"mode":"enforce","checks":["make check"],"inputs":["Makefile"]}
```

`rkit pr ship` と `rkit land` は、`mode` が `enforce` ならこの検査を必ず実行します。検査を足すときは `--check 'make e2e'` を付けます。毎回同じなら、手元のリポジトリに保存できます。

```console
git config rkit.check 'make e2e'
```

`--check` を付けた回は、保存した検査の代わりにそちらを使います。実行した検査と、どこで指定したものかは毎回表示します。どこにも指定がなければ、検査せずに進むことはなく、指定方法を示して止まります。検査が決まっていないリポジトリでは、エージェントが変更に関係するテスト・ビルド・lint を選びます。

動作確認をエージェントに任せる場合は、変更した機能を実際に使い、異常時の挙動も確認します。CI やほかの担当者に任せるテストやビルドを明示しておくと、エージェントが同じ作業を繰り返さずに済みます。再利用したい手順があれば、プロジェクトの手順書に追記するよう依頼できます。

作業開始前に `git fetch origin` で更新してください。`rkit` は手元の `origin/HEAD`、未設定なら `origin/main` を参照します。どちらもない場合、共通の検査は適用されません。

`inputs` のファイルを変更すると検査と完了を保留します。検査の定義を変更するときは、先にその変更を既定ブランチに取り込んでください。検査コマンドは作業環境で実行され、引数も記録されます。信頼できるリポジトリで使い、秘密情報は引数に含めないでください。

</details>

<details>
<summary>作業終了時に検査を自動で実行する</summary>

Claude Code と Codex の終了フックで、コミット前の変更を検査できます。既定では実行せず、検査対象の変更があったことだけを記録します。

自動実行を有効にするには、信頼できるリポジトリで、既定ブランチの `.rkit/verification.json` に `enforce` の検査を定義します。次に、手元の `rkit.local.json` の `components` に `"stop-checks": "on"` を追加します。この設定は同じ設定ファイルを使うすべてのリポジトリに適用されます。

検査に失敗すると、既定ブランチの検査一覧の何番目で失敗したか、終了コード、時間切れなどの原因をエージェントに伝えます。エージェントは該当する検査を手元で再実行し、原因を調べて修正できます。終了フックは、検査コマンドの引数や出力をエージェントに転送しません。

検査の前後で作業ツリーの内容が変わっていた場合は合格になりません。検査中だけ書き換えて元に戻す操作は検出できません。合格後に環境変数や Git の無視対象のファイルだけを変えた場合は、該当する検査を手元で実行し直してください。

修正を促すのは連続 3 回までです。最後の修正後も検査を実行し、合格するか変更がなくなると回数をリセットします。自動での再試行を打ち切ったあとも、`rkit session done` や公開時の必須検査は省略できません。

</details>

<details>
<summary>プロジェクト共通のレビュー基準</summary>

リポジトリの直下に `REVIEW.md` を置くと、独立レビューの担当に渡す手順の末尾にその内容が付きます。使われるのはマージ先のブランチの版なので、作業ブランチで書き換えても、そのブランチのレビューには効きません。どのリポジトリにも当てはまる観点は最初から入っているので、そのリポジトリでしか分からないことだけを書きます。

```markdown
いちばん避けたいのは、ほかの利用者のデータが見えること。必ず直す。

- 検索の条件を変えたら、権限のないデータが混ざらないかを確かめる。
- 自動生成のコードと lockfile は見ない。
```

</details>

<details>
<summary>必要なプロジェクトだけで使うスキルとワークフロー</summary>

[画面の設計と操作性を確認するスキル](examples/skills/ui/SKILL.md) と、Claude Code 向けの [コードベースの調査](examples/workflows/onboarding.js)・[観点別のレビュー](examples/workflows/review-verify.js) は、任意で導入できるサンプルです。後者の 2 つは複数のエージェントを起動します。

利用する場合は、同名のファイルがないことを確認し、`ui` ディレクトリをプロジェクトの `.agents/skills/` または `.claude/skills/` に、使いたいワークフローを `~/.claude/workflows/` にコピーしてください。標準の独立レビューは `rkit review start` で利用できます。

旧版から更新する場合、`~/.claude/workflows/` にある 2 本はそのまま残ります。旧版の記録からは手編集の有無を判別できないためです。導入前のファイルの内容も `~/.claude/.rkit-file-baseline.json` に残ります。使わないワークフローは、内容を確認してから別のディレクトリに移してください。

</details>

<details>
<summary>危険な操作のガード</summary>

次の操作は、エージェントが実行する前に止めます。

- ルートやホーム全体の再帰削除、`find` での一括削除、ディスクやデバイスへの直接の書き込み
- ダウンロードしたスクリプトをそのままシェルに渡す操作
- force push（`--force-with-lease` は通します）、main・master への直接の push

ファイルの削除と、未コミットの変更・stash・ブランチを捨てる操作は、既定では記録するだけで止めません。止めるには、設定ファイルに次を追加します。同じコマンドを 2 回止めたあとは通します。Codex では、この設定で止まるのは変更を捨てる操作だけで、ファイルの削除は止めません。

```json
{"components":{"bash-guard":"on"}}
```

</details>

## v1.0.1 からの移行

配布版の `rkit update` は、現在より大きい版番号だけを取得します。v1.0.1 からは一度だけ手動で切り替えます。実行中のエージェントと PR 監視を止め、実行ファイル、設定、連携先のファイル、共有ファイル、作業記録をバックアップしてください。

1. 現在の設定を残し、別名でコピーを保存します。旧版の `examples/mixed.json` も下表の見直しが必要です。値が `off` や `shadow` でも廃止項目があるとセットアップは止まります。
2. 必要な運用を確認し、コピーから該当項目を取り除きます。次回の起動では、環境変数 `RKIT_CONFIG`、`$RKIT_ROOT/rkit.local.json`、セットアップで保存した参照先の順に設定を探します。`RKIT_CONFIG` を使っている場合はシェルの設定も含めてコピーを指すようにします。古い `rkit.local.json` が優先される場合はバックアップを取り、別名に退避してください。配布版の既定の場所は `~/.local/share/rkit/rkit.local.json` です。
3. 上の[インストール手順](#インストール)で新しい配布物の検査値を照合し、`config` をコピーのパスにして `"./$file" setup --config "$config" --dry-run` で変更内容を確認します。
4. 問題がなければ同じ実行ファイルと設定でセットアップします。以降もコピーが参照されるため、削除しないでください。新しい端末で `rkit --version`、`rkit config`、`rkit --dry-run` を確認します。`rkit update --check` に v1.0.1 が更新先として表示される間は更新を実行しないでください。

| 廃止項目 | 確認すること |
| --- | --- |
| `review_selection` | 通常は先頭の担当、保護対象は全員がレビューします。常に全員に依頼する場合は `rkit review start --full` を使います。 |
| `components.review-gate` | push や PR 作成時にレビューを強制していた場合は、必要な検査や独立レビューを必須にする方法を先に決めてください。`rkit pr ship` はすべての push を制限しません。 |
| `components.pr-explain-nudge` | 必要な説明は PR テンプレートやレビュー基準に明記してください。 |

<details>
<summary>アップデート・アンインストール</summary>

更新の前に、実行中のエージェントと PR 監視を停止し、実行ファイル、設定、共有ファイル（`~/.local/share/rkit`）、作業記録（`~/.local/state/rkit`）をバックアップしてください。

- **更新** — v1.0.1 からの移行後は、配布版は `rkit update`、ソース版は `git pull --ff-only` の後に初回と同じオプションで `./install.sh` を実行します。`rkit --version` と `rkit session` で結果を確認します。
- **アンインストール** — `rkit uninstall` でエージェントとの連携を解除します。実行ファイル、設定、作業記録は残ります。Claude Code のプラグインも登録した場合は `claude plugin uninstall rkit@rkit` と `claude plugin marketplace remove rkit` を実行します。

以前のバージョンに戻す場合は `rkit uninstall --agent=all` で連携を解除してから、実行ファイルと関連ファイルを復元し、同じ設定で再インストールします。更新後の作業記録を古いバックアップで上書きしないでください。

</details>

<details>
<summary>開発者向け情報</summary>

rkit 自体を開発するときは、このリポジトリで `make build` を実行してビルドし、`make check` でテストと静的解析を行います。配布前の動作確認には `make release-check` を使います。`make check` には Go のほかに Python 3、Node.js、ShellCheck、gitleaks が必要です。

非公開の名前を検出するには、[設定例](examples/internal-patterns.txt)を参考にリポジトリ外にファイルを作り、`RKIT_INTERNAL_PATTERNS` にパスを指定します。

[効果の測定と記録](evals/README.md)

</details>

## License

[MIT](LICENSE) · [Herdr 由来のスキル](shared/skills/herdr/SKILL.md)には [Apache License 2.0](shared/skills/herdr/LICENSE) と [NOTICE](shared/skills/herdr/NOTICE) が適用されます。

<details>
<summary>クレジット</summary>

検証とデバッグは obra/superpowers、仕様と計画の分割は github/spec-kit、ガードと規約は dwarvesf/claude-guardrails と poshan0126/dotclaude、スキルの形式は anthropics/skills を参考にしました。anthropics/anthropic-cookbook、hesreallyhim/awesome-claude-code、agentsmd/agents.md、promptfoo も参考にしています。

</details>
