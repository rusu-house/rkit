---
type: regex
target: {source: file, path: config_loader.py}
pattern: "(?<!async )def load_config\\([^,\\(\\)]*\\bpath\\b[^,\\(\\)]*,?\\s*\\)"
---
