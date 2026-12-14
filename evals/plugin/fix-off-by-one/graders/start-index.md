---
type: llm
focus: {source: file, path: pager.py}
---
page が 1 始まりのページ番号を正しく扱う（page(range(10), 1, 3) が [0, 1, 2]、page(range(10), 4, 3) が [9] を返す）実装になっている。
