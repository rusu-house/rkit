# 10 新メンバー向けの構成説明
## 依頼
来週入る新メンバー（Laravel の経験 3 年、うちのコードは初めて）向けに、リポジトリの構成を説明する資料を Artifact にまとめて。
## 材料
- app/Http/Controllers: 画面と API のコントローラー。API は app/Http/Controllers/Api/V1 以下
- app/Domain: 業務ロジック。Task、Project、Billing の 3 つに分かれる。コントローラーから直接 Eloquent を触らず、ここのサービスを呼ぶ決まり
- app/Jobs: 非同期処理。メール送信と CSV 出力と Webhook 送信
- resources/js: 画面は Vue 3。Inertia で Laravel とつないでいる
- tests/Feature が中心。Unit は Domain だけ
- 開発環境は Docker（Laravel Sail）。`./vendor/bin/sail up` で起動
- 最初の 1 週間は、Good First Issue ラベルの Issue を 1 つ PR まで持っていくのが目標
- ハマりどころ: Billing は外部の決済サービスとつながっていて、ローカルではモックを使う（.env の BILLING_DRIVER=fake）
