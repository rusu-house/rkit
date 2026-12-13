"""Executable examples of independent checks, using only temporary Git projects."""
import http.client
import json
import os
from pathlib import Path
import shlex
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer


def api():
    # Exercise request parsing, status and response, not just the handler's return value.
    namespace = {}
    exec(Path("service.py").read_text(), namespace)

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            status, response = namespace["create"](body)
            self.send_response(status)
            self.end_headers()
            self.wfile.write(json.dumps(response).encode())

        def log_message(self, *args):
            pass

    with HTTPServer(("127.0.0.1", 0), Handler) as server:
        server.timeout = 3
        for data, status, result in [({"value": 0}, 201, {"saved": 0}), ({}, 400, {"error": "missing"})]:
            thread = threading.Thread(target=server.handle_request)
            thread.start()
            conn = http.client.HTTPConnection(*server.server_address, timeout=3)
            try:
                conn.request("POST", "/items", json.dumps(data))
                response = conn.getresponse()
                if response.status != status or json.loads(response.read()) != result:
                    return 1
            finally:
                conn.close()
                thread.join()
    return 0


def migration():
    db = sqlite3.connect(":memory:")
    try:
        db.execute("CREATE TABLE items (id INTEGER PRIMARY KEY, label TEXT)")
        rows = [(1, "日本語"), (7, None), (9, "")]
        db.executemany("INSERT INTO items VALUES (?,?)", rows)
        db.executescript(Path("up.sql").read_text())
        if db.execute("SELECT id,label,display FROM items ORDER BY id").fetchall() != [
                (i, name, name or "") for i, name in rows]:
            return 1
        db.executescript(Path("down.sql").read_text())
        return int(db.execute("SELECT * FROM items ORDER BY id").fetchall() != rows
                   or db.execute("PRAGMA integrity_check").fetchone() != ("ok",))
    finally:
        db.close()


def properties():
    ns = {}
    exec(Path("maths.py").read_text(), ns)
    for a in range(-100, 101):
        for b in range(1, 20):
            q, r = ns["split"](a, b)
            if a != b*q + r or not 0 <= r < b:
                return 1
            print(q, r)
    return 0


class TaskChecks(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name) / "repo"
        self.root.mkdir()
        self.binary = shutil.which(os.environ.get("RKIT_BIN", "rkit"))
        self.assertIsNotNone(self.binary)
        self.binary = str(Path(self.binary).resolve())
        self.env = dict(PATH=os.environ["PATH"], HOME=self.tmp.name,
                        NODE_PATH=os.getenv("NODE_PATH", ""), RKIT_STATE_DIR=self.tmp.name + "/state",
                        GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)
        subprocess.run(["git", "init", "-qb", "main"], cwd=self.root, env=self.env, check=True)
        subprocess.run(["git", "-c", "user.name=Test", "-c", "user.email=test@example.org",
                        "commit", "--allow-empty", "-qm", "base"], cwd=self.root, env=self.env, check=True)

    def session(self, *args, code=0):
        result = subprocess.run([self.binary, "session", *args], cwd=self.root, env=self.env,
                                capture_output=True, text=True, timeout=40)
        self.assertEqual(result.returncode, code, result.stderr)
        return result.stdout.strip()

    def repair(self, name, bad, good, probe, flag="--regression"):
        target = self.root / name
        target.write_text(bad)
        directory = self.session("new", name, flag, shlex.join(probe))
        self.session("baseline", directory, "--", *probe)
        self.session("done", directory, "premature", code=1)
        target.write_text(good)
        self.session("verify", directory, "--", *probe)
        self.session("done", directory, "checked")

    def test_http(self):
        self.repair("service.py", "def create(d):return 201,{'saved': d.get('value')}",
                    "def create(d):return (201,{'saved':d['value']}) if 'value' in d else (400,{'error':'missing'})",
                    [sys.executable, __file__, "api"])

    def test_data(self):
        (self.root / "down.sql").write_text("ALTER TABLE items DROP COLUMN display;")
        prefix = "ALTER TABLE items ADD COLUMN display TEXT; UPDATE items SET display="
        self.repair("up.sql", prefix + "label;", prefix + "coalesce(label,'');",
                    [sys.executable, __file__, "migration"])

    def test_refactor(self):
        self.repair("maths.py", "def split(a,b):return a//b,a%b", "def split(a,b):return divmod(a,b)",
                    [sys.executable, __file__, "properties"], "--equivalent")

    @unittest.skipUnless(os.getenv("RKIT_BROWSER_TEST") == "1", "requires Playwright and Chrome")
    def test_browser(self):
        prefix = '<button onclick="document.querySelector(\'output\').textContent=\''
        suffix = '\'">Save</button><output></output>'
        self.repair("index.html", prefix + 'pending' + suffix, prefix + 'saved' + suffix,
                    ["node", str(Path(__file__).with_name("browser.cjs"))])


if __name__ == "__main__":
    probes = {"api": api, "migration": migration, "properties": properties}
    if len(sys.argv) == 2 and sys.argv[1] in probes:
        try:
            result = probes[sys.argv[1]]()
        except Exception:
            sys.exit(2)
        sys.exit(result)
    unittest.main()
