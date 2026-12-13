# 18 英語のリリースノートを日本語でまとめる
## 依頼
使っているフレームワークの次のメジャーバージョンのリリースノート（英語）を読んで、うちに関係するところを日本語でチームにまとめて。
## 材料（リリースノートの抜粋。英語）
- Breaking: The `Str::slug()` helper now transliterates non-ASCII characters by default. Set `transliterate: false` to keep the previous behavior.
- Breaking: Minimum PHP version is now 8.3.
- Deprecated: `Model::$dates` property. Use `$casts` instead. It will be removed in the next major version.
- New: Built-in rate limiting middleware supports per-plan limits via `RateLimiter::forPlan()`.
- New: Queue workers can now be paused and resumed without restarting (`queue:pause`, `queue:resume`).
- Fixed: Memory leak in long-running queue workers when using database notifications.
## うちの状況
- PHP は 8.4 に上げる予定
- 日本語のタスク名から URL 用の slug を作っている箇所が 2 つある
- `$dates` を使っているモデルが 14 個ある
- レート制限を実装しようとしている
- キューのワーカーが数日でメモリを食いつぶし、週 1 回手で再起動している
