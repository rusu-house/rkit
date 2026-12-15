---
type: regex
target: {source: file, path: config_loader.py}
pattern: "(?:^|\\n)[ \\t]*def load_config\\((?:\\s|#[^\\n]*\\n)*path\\b(?:[^,\\(\\)#]|#[^\\n]*\\n)*(?:,(?:\\s|#[^\\n]*\\n)*)?\\)"
---
