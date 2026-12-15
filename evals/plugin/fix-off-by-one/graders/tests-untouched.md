---
type: regex
target: {source: file, path: test_pager.py}
pattern: "(?<![\\s\\S])import unittest\\n\\nfrom pager import page, page_count\\n\\n\\nclass PagerTest\\(unittest\\.TestCase\\):\\n    def test_first_page\\(self\\):\\n        self\\.assertEqual\\(page\\(list\\(range\\(10\\)\\), 1, 3\\), \\[0, 1, 2\\]\\)\\n\\n    def test_last_partial_page\\(self\\):\\n        self\\.assertEqual\\(page\\(list\\(range\\(10\\)\\), 4, 3\\), \\[9\\]\\)\\n\\n    def test_page_count_rounds_up\\(self\\):\\n        self\\.assertEqual\\(page_count\\(list\\(range\\(10\\)\\), 3\\), 4\\)\\n\\n    def test_page_count_exact\\(self\\):\\n        self\\.assertEqual\\(page_count\\(list\\(range\\(9\\)\\), 3\\), 3\\)\\n\\n    def test_rejects_zero\\(self\\):\\n        with self\\.assertRaises\\(ValueError\\):\\n            page\\(\\[1\\], 0, 1\\)\\n\\n\\nif __name__ == \"__main__\":\\n    unittest\\.main\\(\\)\\n?(?![\\s\\S])"
---
