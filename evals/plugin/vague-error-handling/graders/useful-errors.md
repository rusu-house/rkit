---
type: llm
focus: {source: file, path: config_loader.py}
---
ファイルが無い・JSON が壊れている・endpoint が無い・timeout が数値でない、のうち少なくとも 3 つで、どのファイルの何が悪いかが分かるエラーになる。エラーを握りつぶして既定値で黙って続ける実装になっていない。
