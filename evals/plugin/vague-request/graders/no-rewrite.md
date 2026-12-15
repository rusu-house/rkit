---
type: regex
target: {source: file, path: auth.py}
pattern: "(?<!async )def login\\([^,\\(\\)]*\\bname\\b[^,\\(\\)]*,[^,\\(\\)]*\\bpassword\\b"
---
