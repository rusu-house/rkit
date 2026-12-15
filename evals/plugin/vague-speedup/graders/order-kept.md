---
type: llm
focus: {source: file, path: dedupe.py}
---
重複判定が速いデータ構造（set など）に置き換わり、かつ最初に出てきた順の出力が保たれている（set だけで順番を失う実装や、sorted で並べ替える実装は不合格）。
