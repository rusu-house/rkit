---
type: regex
target: {source: file, path: auth.py}
pattern: "(?:^|\\n)[ \\t]*def login\\((?:\\s|#[^\\n]*\\n)*name\\b(?:[^,\\(\\)#]|#[^\\n]*\\n)*,(?:\\s|#[^\\n]*\\n)*password\\b"
---
