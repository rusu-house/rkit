import hashlib
import importlib.util
import json
from pathlib import Path

EVALS = Path(__file__).resolve().parent.parent
ROOT = EVALS.parent


def rows(path):
    """JSONL のファイルを行ごとの dict の列にする。無ければ空。"""
    return [json.loads(line) for line in path.read_text().splitlines() if line.strip()] if path.exists() else []


def load(path, name=None):
    """ディレクトリ名にハイフンを含む eval のモジュールを、パスから読み込む。"""
    path = Path(path).resolve()
    name = name or "evals_" + "_".join(path.relative_to(EVALS).with_suffix("").parts).replace("-", "_")
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def files_sha(root, paths):
    """与えられた順序で相対パスと内容を記録する。並べ替えは呼び出し元で行う。"""
    digest = hashlib.sha256()
    for path in paths:
        digest.update(str(path.relative_to(root)).encode() + b"\0" + path.read_bytes() + b"\0")
    return digest.hexdigest()
