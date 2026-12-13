# 公開版の既定ブランチは preview。初回コミットも含め、現在の履歴全体を検査する。
export RANGE ?= HEAD

# 検査の一覧は go run ./cmd/check check --list で確認できる。
.PHONY: help build check check-go check-code check-boundary check-public release-check parity go-build release-check-go

help:  ## この一覧
	@grep -hE '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  make %-15s %s\n", $$1, $$2}'

build:  ## 配布版と同じソースから rkit をビルドする
	CGO_ENABLED=0 go build -trimpath -o target/release/rkit ./cmd/rkit

check:  ## コードを検査し、公開できない情報が含まれていないか確認する
	go run ./cmd/check check

check-public:  ## 特定の組織や端末に依存する表現・パス・リンクを検査する
	go run ./cmd/check check-public

check-code:  ## 非公開の検出パターンや認証情報を使わずにコードを検査する
	go run ./cmd/check check-code

check-boundary:  ## RANGE で指定したコミットに非公開の名称や機密情報がないか確認する
	@go run ./cmd/check check-boundary

release-check:  ## 4 環境向けにビルドし、配布ファイルをオフラインで検証する
	bash scripts/release-check.sh

go-build:  ## テスト用エージェントを登録できる比較用バイナリを作る
	go build -tags harness_test -o target/go/rkit ./cmd/rkit

check-go: go-build  ## Go の静的検査と単体・統合テスト
	go vet ./...
	AI_HARNESS_PARITY_BIN="$(CURDIR)/target/go/rkit" go test -count=1 ./...

parity:  ## 旧 Rust 版との互換性をテストする。FILTER で対象を指定可能
	bash scripts/parity.sh

release-check-go: release-check
