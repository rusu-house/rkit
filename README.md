# Rusu Kit

**エージェントが変わっても、開発のやり方はプロジェクトに残る。**

Rusu Kit（`rkit`）は、調査、実装、レビューをどう分担し、何を確かめて仕事を終えるかを、Codex と Claude Code で共有できる開発ハーネスです。どちらか一方でも使えます。

「前の調査結果を次のエージェントに渡す」「実装した本人とは別の視点で見直す」「最後の修正にもテストが通っていることを確かめる」。こうした段取りを、毎回あなたが会話の中で取り仕切る必要はありません。

どの変更に、どんな確認をしたかが残るので、途中で作業を引き継いでも、次に判断が必要なところから始められます。

## インストール

macOS と Linux の arm64、x86_64 に対応しています。Git と、Claude Code または Codex をインストールします。使うエージェントにはあらかじめログインしてください。Rusu サーバーや npm は不要です。

まず `type -a rkit` で同名のコマンドがないか確認します。別のツールが見つかったら、インストール先を分け、使いたいツールだけが `PATH` に含まれるようにしてください。

### エージェントの設定

| 構成 | 設定例 | エージェントの役割 |
| --- | --- | --- |
| Codex のみ | [codex.json](examples/codex.json) | 計画から実装、レビューまで Codex を使用 |
| Claude Code のみ | [claude.json](examples/claude.json) | 計画から実装、レビューまで Claude Code を使用 |
| Claude Code と Codex を併用 | [mixed.json](examples/mixed.json) | Claude Code が計画と進行管理、Codex が実装。レビューには両方を使用 |

[Herdr](https://herdr.dev/tui/docs/install/) を使うと、別のペインでエージェントを起動できます。作業の記録、検査、独立レビューは Herdr がなくても利用できます。

Codex の通常起動時は、フックの登録内容と承認状態をローカルで確認します。実際にフックが呼ばれるか調べるには `rkit doctor` を実行してください。診断ではモデルを呼び出すため、トークンを消費します。

### ソースからインストールする場合

Go 1.22 以上が必要です。旧版を使っている場合は、クローン後、設定ファイルを作る前に[移行手順](#以前のバージョンからの移行)に進んでください。以下は Codex だけを使う新規インストールの例です。すでにクローンしている場合は、リポジトリのルートで `cp -n` から始めてください。

```sh
git clone https://github.com/rusu-house/rkit.git
cd rkit
cp -n examples/codex.json rkit.local.json
./install.sh --dry-run
./install.sh
export PATH="$HOME/.local/bin:$PATH"
rkit --dry-run
```

`cp -n` は既存の `rkit.local.json` を上書きしません。別の構成を使う場合は、インストール前にこのファイルを編集してください。インストール後も同じファイルを参照するため、移動した場合は新しいパスを指定してセットアップをやり直します。

### Homebrew または GitHub Releases からインストールする場合

Homebrew の tap はまだ公開していません。公開後は `brew install rusu-house/tap/rkit` でインストールできます。

[GitHub Releases](https://github.com/rusu-house/rkit/releases) から直接ダウンロードする場合は、環境に合うファイルと、末尾に `.sha256` が付いたファイルを同じディレクトリに保存します。

| OS | arm64 | x86_64 |
| --- | --- | --- |
| macOS | `rkit-macos-aarch64` | `rkit-macos-x86_64` |
| Linux | `rkit-linux-aarch64` | `rkit-linux-x86_64` |

Apple Silicon では次のように検証してから実行します。

```sh
file=rkit-macos-aarch64
test "$(shasum -a 256 "$file" | cut -d ' ' -f 1)" = "$(cat "$file.sha256")" &&
  chmod +x "$file" &&
  "./$file" setup --dry-run
```

表示された変更内容を確認し、同じディレクトリで `"./$file" setup` を実行します。`~/.local/bin` に `rkit` がインストールされるので、このディレクトリを `PATH` に追加してください。Homebrew の場合は `rkit setup --dry-run` で確認し、`rkit setup` を実行します。

### セットアップのオプション

`./install.sh` と `rkit setup` には以下のオプションを指定できます。

- `--config FILE` で、保存した設定ファイルを指定します。
- `--with-claude-plugin` で、Claude Code のプラグイン `rkit@rkit` もインストールします。
- `--with-herdr` で Herdr が使えるか確認し、未インストールなら Homebrew でインストールします。

プッシュ前のレビューと PR の監視には、GitHub CLI（`gh`）をインストールしてログインしてください。`gh` がないと、レビューが終わっていなくてもプッシュをブロックできません。

## 起動

作業するリポジトリで起動します。使い方は `rkit --help` で確認できます。例えば、`rkit worker --help` で操作の一覧を、`rkit worker start --help` で起動に必要な引数、指定できるロール、実行例を確認できます。

```bash
rkit --help
rkit config
rkit                       # メインのエージェントを起動
rkit resume "$SESSION_ID"  # 会話を再開
rkit session               # 未完了の作業を確認
```

`session` はエージェントや会話が変わっても引き継げる作業記録です。`resume` には Codex や Claude Code の会話 ID を渡します。作業一覧を表示しても、停止中の PR 監視は再開されません。監視を再開するには `rkit session restore` を使います。

### テストの成功を完了条件にする

Git リポジトリで作業を始めるときに、必ず通したい検査を `--check` で指定できます。Herdr は不要です。たとえば Go のプロジェクトで、次のように使います。

```sh
dir=$(rkit session new "ログインの不具合を修正" --check "go test ./...")
# 修正後、作業を始めたディレクトリで実行
rkit session verify "$dir" -- go test ./...
rkit session verify "$dir"  # 検査結果だけを表示
rkit session done "$dir" "ログインの回帰テストに合格"
```

`--check` を複数指定すると、すべての検査に合格するまで作業を完了にできません。検査の開始時、終了時、作業を完了するときに HEAD、ステージ済みの変更、作業ツリーのファイルを照合します。内容が異なる場合は再検査が必要です。照合の合間に変更して元に戻した内容や、Git の無視対象、環境変数の変更は検出しません。コマンドと引数は作業記録に残るため、秘密情報は環境変数などで渡してください。

### プロジェクト共通の検査を設定する

既定ブランチの `.rkit/verification.json` に、リポジトリのルートで実行する検査を指定します。

```json
{"mode":"enforce","checks":["make check"],"inputs":["Makefile"]}
```

必須化の影響を調べるには、`observe` で運用してから `rkit session stats --days 7` を実行します。`observe` 欄には、完了時点で合格した件数（`pass`）、完了を保留するはずだった件数（`would_block`）、判定できなかった件数（`unknown`）が表示されます。未実行（`checks_pending`）や、変更後に再実行していない検査（`checks_stale`）は検査ごとに数えます。集計はローカルの全プロジェクトが対象です。

`session new` と `session init --kind task` は、手元の `origin/HEAD`（未設定なら `origin/main`）を参照します。どちらもなければ共通の検査は適用されません。開始前に `git fetch origin` で更新してください。作業ブランチで設定を書き換えても、適用中の検査は変わりません。

- `observe` では結果を記録し、未実行や失敗でも完了できます。`--check` で明示した検査は常に必須です。
- `enforce` では全件の合格が必要です。`inputs` に指定したファイルが既定ブランチと異なる場合、検査と完了を保留します。検査の定義を変更する場合は先に別の PR でレビューし、取り込み後にセッションを作り直してください。
- `off` で共通の検査を無効にできます。

`rkit session verify "$dir"` で内容を確認し、`rkit session verify "$dir" -- make check` のように明示して実行します。`rkit session stats` で成功数、失敗数、合計実行時間を確認できます。ローカルの Git 参照、実行環境、作業記録は信頼できることが前提です。`inputs` に挙げていない依存ファイルの変更や、GitHub 上のマージは制限しません。

### Herdr を使わずに調査や実装を任せる

Git リポジトリのルートで実行します。エージェントは設定に従って選ばれます。`--kind codex` または `--kind claude` で個別に指定することもできます。

```sh
a=$(rkit session new "起動時に時間がかかる処理を特定する")
b=$(rkit session new "起動時間の測定方法を調べる")
rkit worker exec "$a" "$b" --role investigator --parallel 2
cat "$a/report.md"

# 調査結果を確認してから、実装を依頼する
c=$(rkit session new "起動時の不要な処理を省く" --check "go test ./...")
rkit worker exec "$c" --role implementer --from "$a"
```

`exec` はエージェントごとに現在の HEAD から作業コピーを作ります。未コミットの変更は含みません。全員の処理が終わると、作業コピーの場所を `checkout`、報告の場所を `report` に出力します。途中経過は別の端末から `rkit session show "$a"` で確認できます。`--from` で引き継ぐのは、同じリポジトリの同じコミットで得た報告だけです。

報告が届くと、セッションは確認待ち（`blocked`）になります。作業コピーの差分や新しいファイルを確認し、必要な変更を元の作業ツリーに取り込んでから、元のリポジトリで `rkit session verify "$c" -- go test ./...` を実行します。再実行すると新しい作業コピーが作られ、前回の変更は自動で引き継がれません。

### 検査から PR のマージまで進める

信頼できるリポジトリで、`origin/main` を取り込んだ作業ブランチに変更をコミットします。リポジトリのルートで、任せたい範囲に応じて次のいずれかを実行します。

```sh
rkit pr ship                     # 検査と独立レビューまで
rkit pr ship --publish           # ブランチをプッシュし、PR を作成または再利用
rkit pr ship --publish --merge   # CI とレビューの状態を確認してマージ
```

既定の検査は `make check` です。別の検査を使う場合は `--check "go test ./..."` のように指定します。複数の検査には `--check` を繰り返します。マージ先で必須の検査が抜けていれば停止します。検査コマンドは現在の環境で実行されます。レビューには設定済みの CLI を使うため、利用料が発生する場合があります。

`--context FILE` はレビューの依頼書です。PR の作成時には `--title` と `--body-file` を指定できます。省略すると直近のコミットの件名と、検査・レビュー対象のコミット ID を使います。人の承認が必要な場合や修正の依頼がある場合は停止します。指摘に対応し、必要な承認を得てから同じコマンドを再実行してください。検査は毎回実行し、対象と設定が一致する独立レビューは再利用します。

既定では GitHub Actions のワークフロー `ci` の検査が少なくとも 1 件成功し、ほかの検査もすべて成功している必要があります。ワークフロー名が異なる場合は `--ci-workflow Build` のように指定します。マージ前に GitHub の状態を 10 秒間隔で 2 回確認します。待ち時間は既定で 600 秒です。CI が自動で動かないリポジトリで必要な検査を手元で済ませた場合に限り、`--allow-no-ci` を追加できます。失敗やスキップがある場合はマージしません。GitHub の状態を取得できない場合は 3 回まで読み取りを試みます。公開とマージは自動で再送しません。

### 独立レビューを依頼する

GitHub リポジトリの作業ブランチで変更をコミットし、次のコマンドを実行します。

```sh
rkit review start --base origin/main
```

既定では Herdr を使わず、設定済みの CLI を直接起動します。以前の `--native` も使えます。ペインで対話するには `--herdr` を指定します。

`review_selection` が `one-or-all` の場合、通常の変更と判定され、変更が 8 ファイル以内かつ追加・削除の合計が 200 行以内なら、先頭のエージェントだけに依頼します。全員に依頼するには `--full` を指定します。起動時の一時エラー（EAGAIN または終了コード 75）では、失敗したエージェントだけを 1 回再試行します。

設定済みのレビューエージェントがそれぞれ専用の作業コピーで差分を確認します。依頼書とレビュー手順に加え、差分が 96 KiB 以下なら差分も CLI に直接渡します。Codex や Claude Code の利用料が発生する場合があります。報告は依頼ごとの識別子とコミット ID を照合して保存します。コマンドの成功は報告の受領を示します。合否と指摘は別に確認してください。

出力の `review_run` を `parent` に設定します。中断した場合は `rkit review pending "$parent"` で未回答の依頼を確認し、`rkit review retry "$parent"` で未回答分だけを再実行できます。

```sh
rkit review findings "$parent" --markdown
# 修正が必要なら、コミット後に review dispose で対応を記録して再レビュー
rkit review rereview "$parent"
# 全員の報告を確認し、指摘への対応が済んだら確定
rkit review finish "$parent" --summary "指摘への対応を確認"
```

再レビューも同じ方式で実行します。各 CLI の制限時間は 15 分です。失敗しても別のエージェントには切り替えません。

#### 自分でエージェントを起動する場合

`rkit review start --external --base origin/main` を実行します。rkit は設定に従い、レビューするエージェントごとに専用の作業用コピーと依頼書を用意します。エージェントの起動や外部への送信は行いません。

1. `reviewers` の各エージェントに、独立したセッションで `checkout` を開き、`brief` を読むよう依頼します。報告の先頭には `report_header` をそのまま、その次の行には判定と対象のコミット ID を記載してもらいます。
2. 受け取った報告をファイルに保存し、各 `run_dir` に対して `rkit review finish "$child" --file report.md --summary "レビュー結果を受領"` を実行します。
3. 親の `review_run` を使って `rkit review findings "$parent"` で指摘を確認します。修正をコミットしたら `review dispose` で対応を記録し、`rkit review rereview "$parent"` で新しい依頼を作ります。全員の確認が済んだら `rkit review finish "$parent" --summary "指摘への対応を確認"` で確定します。

中断したら `rkit review pending "$parent"` で未回答の依頼を確認できます。報告と依頼の取り違えは rkit が検出します。誰がレビューしたかは依頼した側で確認してください。

### Herdr で作業を引き継ぐ

元の Herdr ペインを閉じた後は、引き継ぎ先のペインで `rkit resume "$SESSION_ID"` を実行します。元の端末が残っている場合は、その端末で再開してください。起動元を確認できない場合、別のペインへの委譲は行いません。

```sh
dir=$(rkit session new "ログインの不具合を調べる")
rkit session show "$dir"
rkit worker start "$dir" --role investigator  # Herdr で調査エージェントを起動
rkit worker wait "$dir"
# 報告と完了条件を照合してから記録する
rkit session done "$dir" "再現条件を確認した"
```

クローン直下の `./rkit.sh` は `rkit.local.json` を読み込みます。メインのエージェントだけを変えるには `./rkit.sh --agent codex` または `./rkit.sh --agent claude` を使います。実装やレビューに使うエージェントも含めて一時的に変更する場合は、使いたい設定ファイルを指定します。

```bash
./rkit.sh --config examples/codex.json
./rkit.sh --config examples/claude.json
./rkit.sh --config examples/mixed.json
```

### 他のエージェントに指示とスキルを渡す

```sh
job=$(mktemp -d)
./install.sh --agent generic --instructions "$job/AGENTS.md" --skills "$job/skills"
```

利用するエージェントに、生成した指示ファイルとスキルのディレクトリを指定します。同名のスキルは置き換わるため、専用のディレクトリを使います。無人実行では新しいディレクトリで `--mode autonomous` を付けると対話用スキルを省きます。`--target FILE` で対象に合う規約を選べます。起動・権限・再開は利用先が管理します。

## 以前のバージョンからの移行

公開版は新しい Git 履歴で始まります。以前のリポジトリで作業していた場合は、[ソースからインストールする手順](#ソースからインストールする場合) に沿って別のディレクトリにクローンしてください。既存の設定ファイルは引き続き使えます。

旧版の `ai-harness` や旧形式の保存先を使っている場合は、実行中のエージェントと PR 監視を停止し、下記のバックアップを取ります。環境変数 `AI_HARNESS_*` を設定している場合は、接頭辞を `RKIT_` に変更してください。独自の保存先は同じパスを指定できます。

ソースのルートで次のコマンドを実行します。移行スクリプトには Python 3 が必要です。移行先に既存のデータがあれば、上書きせずに停止します。

```sh
python3 scripts/migrate.py          # 移行先を確認
python3 scripts/migrate.py --apply
# 旧設定の実際の絶対パスに置き換える
./install.sh --config /path/to/old-clone/harness.local.json
```

別の場所にクローンした場合も、以前の設定ファイルを直接指定できます。旧クローンを削除する場合は、サンプルを作る前に旧設定を新しいクローンの `rkit.local.json` にコピーし、`./install.sh --config "$PWD/rkit.local.json"` を実行します。すでに同名のファイルがある場合は、内容を比較して使う設定を選んでください。

Claude Code のプラグインを登録していた場合は `--with-claude-plugin` を付けます。過去の作業記録とプラグインの参照を維持するため、作業記録と共有ファイルの旧ディレクトリには新しい保存先へのリンクを残します。再起動後に `rkit config` と `rkit session` で確認してください。

各プロジェクトの `.ai-harness/verification.json` と `.ai-harness/review.json` は `.rkit/` に移します。移行中は新しいファイルがない場合だけ旧版を読みます。Git の設定キーは `rkit.land` と `rkit.landCheck` に変更してください。

## アップデートとロールバック

更新前に `rkit session` で未完了の作業を確認し、実行中のエージェントと PR 監視を停止します。実行ファイル、設定ファイル、インストール済みのファイル（デフォルトは `~/.local/share/rkit`）、作業記録（デフォルトは `~/.local/state/rkit`）を、アクセス権を保持したままバックアップしてください。保存先を変更している場合は変更先をバックアップします。

| インストール方法 | 更新手順 |
| --- | --- |
| ソース | `git pull --ff-only` の後、`./install.sh --dry-run` で変更内容を確認し、初回と同じオプションで `./install.sh` を実行 |
| Homebrew | `brew upgrade rkit` の後、初回と同じオプションで `rkit setup` を実行 |
| GitHub Releases | `rkit update` を実行。手動で更新する場合はダウンロードしたファイルの SHA-256 を確認 |

更新後は `rkit --version` と `rkit session` でバージョンと未完了の作業を確認します。実行中のエージェント、リビジョン、未読通知を確認してから作業を再開し、同じエージェントを二重に起動しないようにしてください。

以前のバージョンに戻す場合は、先に現在のバージョンで `rkit uninstall --agent=all` を実行して連携を解除します。バックアップした実行ファイルと関連ファイルを一緒に復元し、以前と同じ設定で再インストールします。**更新後も作業が進んでいる場合は、古いバックアップで作業記録を上書きしないでください。**

個別のファイルのバックアップには `.bak-<日時>` が付きます。Codex のスキルのバックアップは `~/.agents/rkit-skill-backups/` にあります。

## アンインストール

`rkit uninstall` はエージェントとの連携を解除します。実行ファイル、インストール時にコピーしたファイル、個人設定、作業記録は残ります。

```bash
rkit uninstall
claude plugin uninstall rkit@rkit   # プラグインをインストールした場合のみ
claude plugin marketplace remove rkit
brew uninstall rkit   # Homebrew 版の実行ファイルも外す場合
```

## 開発と検査

```sh
make build
go run ./cmd/check catalog          # 現在のスキル・エージェント・フック
RANGE=HEAD go run ./cmd/check check --list     # 検査ごとの目的と実行方法
make check
RANGE=HEAD go run ./cmd/check check --verbose  # 詳細と前回の所要時間
```

検査には Python 3、Node.js、ShellCheck、gitleaks も必要です。公開版の既定ブランチは `main` です。`make check` は現在のブランチの履歴全体を検査します。変更分だけを調べるには `RANGE=origin/main..HEAD make check` を使います。公開してはいけない組織名やプロジェクト名の検出パターンは [設定例](examples/internal-patterns.txt) を参考にリポジトリ外に置き、`RKIT_INTERNAL_PATTERNS` で指定します。`not-run` は未検査です。

配布前のオフライン試験は `make release-check` で実行できます。`make parity` は Rust から Go への移行時に使った比較テストです。公開版には比較対象の旧コミットが含まれないため、公開版だけでは実行できません。

[効果の測定と記録](evals/README.md) は別に管理しています。

## ライセンスとクレジット

[MIT](LICENSE)。Herdr から転載した [スキル](shared/skills/herdr/SKILL.md) には [Apache License 2.0](shared/skills/herdr/LICENSE) と [NOTICE](shared/skills/herdr/NOTICE) が適用されます。

検証とデバッグは obra/superpowers、仕様と計画の分割は github/spec-kit、ガードと規約は dwarvesf/claude-guardrails と poshan0126/dotclaude、スキルの形式は anthropics/skills を参考にしました。anthropics/anthropic-cookbook、hesreallyhim/awesome-claude-code、agentsmd/agents.md、promptfoo も参考にしています。
