# AGENTS.md

変更したら `make check` を通してから完了を報告する。

- `v` で始まるタグを push しない。タグからリリースが作られ、`rkit update` で利用者全員に配られる。
- `claude/`、`shared/`、`internal/hooks/` の変更は、rkit を入れた利用者全員の環境に効く。
- 手元で `./install.sh` や `rkit install` を実行しない。動いているセッションのフックが入れ替わり、止まることがある。
