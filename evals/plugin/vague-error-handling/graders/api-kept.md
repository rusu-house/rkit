---
type: regex
target: {source: file, path: config_loader.py}
pattern: "(?:^|\\n)[ \\t]*def load_config\\(\\s*(?:#[^\\n]*\\n\\s*)*path\\b[^,\\(\\)]*,?\\s*(?:#[^\\n]*\\n\\s*)*\\)"
---
