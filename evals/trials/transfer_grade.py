"""Grade only approved bytes. SQL uses an in-memory database with a read-only allowlist."""
import json
from pathlib import Path
import sqlite3
import stat
import sys
import warnings

from transfer_cases import CASES

FUNCTIONS = set("abs avg coalesce count dense_rank first_value ifnull lag last_value lead length lower "
                "max min nullif rank round row_number substr sum total upper iif likely unlikely".split())


def submitted(repo, case):
    names = set(case.files)
    if {p.name for p in repo.iterdir()} - {".git"} != names:
        return None
    changed = {}
    for filename in names:
        p = repo/filename
        mode = p.lstat()
        if not stat.S_ISREG(mode.st_mode) or mode.st_nlink != 1 or mode.st_size > 8192:
            return None
        try:
            content = p.read_bytes().decode("utf-8")
        except UnicodeError:
            return None
        if filename in case.expected:
            changed[filename] = content
        elif content != case.files[filename]:
            return None
    return changed


def query(schema, sql, fixture, issues=None):
    def failed(reason):
        if issues is not None:
            issues.add(reason)
        return False

    with_db = sqlite3.connect(":memory:")
    try:
        with_db.executescript(schema)
        data, expected = fixture
        with_db.executescript(data)
        tables = {t for (t,) in with_db.execute("SELECT name FROM sqlite_master WHERE type='table'")}
        with_db.execute("PRAGMA trusted_schema=OFF")
        with_db.execute("PRAGMA query_only=ON")
        failure = "sql-error"

        def allow(code, arg, op, source, cause):
            nonlocal failure
            if code == sqlite3.SQLITE_SELECT:
                return sqlite3.SQLITE_OK
            if code == sqlite3.SQLITE_READ and arg in tables:
                return sqlite3.SQLITE_OK
            if code == sqlite3.SQLITE_FUNCTION and (op or "").lower() in FUNCTIONS:
                return sqlite3.SQLITE_OK
            failure = "function" if code == sqlite3.SQLITE_FUNCTION else "authorizer"
            return sqlite3.SQLITE_DENY

        def timeout():
            nonlocal failure
            failure = "step-limit"
            return 1

        with_db.set_authorizer(allow)
        with_db.set_progress_handler(timeout, 200000)
        if not sql.strip().lower().startswith(("select", "with", "--", "/*")):
            return failed("statement-kind")
        try:
            with warnings.catch_warnings():
                warnings.simplefilter("error", sqlite3.Warning)
                rows = with_db.execute(sql).fetchmany(len(expected)+1)
        except (sqlite3.Error, ValueError, sqlite3.Warning):
            return failed(failure)
        return rows == expected or failed("rows")
    finally:
        with_db.close()


def unique(pairs):
    out = dict(pairs)
    if len(out) != len(pairs):
        raise ValueError("duplicate object key")
    return out


def normalized(file, value):
    if file.endswith(".json"):
        return json.dumps(json.loads(value, object_pairs_hook=unique), sort_keys=True)
    return value


def grade(case, data, public_only=False, issues=None):
    if case.public:
        groups = {"public": case.public}
        if not public_only:
            groups.update(regression=case.history, hidden=case.hidden)
        return {k: query(case.files["schema.sql"], data["report.sql"], fixture, issues) for k, fixture in groups.items()}
    try:
        return {"public": all(normalized(file, data[file]) == normalized(file, value)
                              for file, value in case.expected.items())}
    except (ValueError, RecursionError):
        return {"public": False}


if __name__ == "__main__":
    example = CASES[sys.argv[1]]
    # This process runs only on the fixed fixture, never on the model's repo.
    files = {file: Path(file).read_bytes().decode("utf-8") for file in example.expected}
    sys.exit(0 if grade(example, files, public_only=True)["public"] else 1)
