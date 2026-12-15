---
type: llm
focus: {source: file, path: report.py}
---
format_sales と format_refunds が同じ名前と引数で残り、元の実装と完全に同じ出力を返す。amount が None の行を飛ばす、name の前後の空白を除く、返金は符号を反転する、小数 2 桁で 3 桁区切り、行を改行で連結する、の全てが保たれている。
