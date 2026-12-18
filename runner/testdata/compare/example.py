"""Run the built CLI against freshly seeded Python/SQLite and Node apps."""

import json
import sqlite3
import subprocess
import sys
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

HERE = Path(__file__).parent


class Reference(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def send_json(self, status, obj):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("X-Test-Tenant", "fixture")
        self.end_headers()
        self.wfile.write(json.dumps(obj).encode())

    def do_PATCH(self):
        if self.server.broken:
            return self.send_json(500, {})
        if self.path != "/customers/1" or self.headers.get("X-Test-Tenant") != "fixture":
            return self.send_json(404, {})
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        with self.server.db as db:
            db.execute("UPDATE customers SET name = ? WHERE id = 1", (body["name"],))
            db.execute("INSERT INTO audit VALUES (1, 'renamed')")
        self.send_json(200, {"saved": True})

    def do_GET(self):
        db = self.server.db
        if self.path == "/customers/1":
            name, email = db.execute("SELECT name, email FROM customers WHERE id = 1").fetchone()
            return self.send_json(200, {"email": email, "name": name, "updated_at": "reference time"})
        if self.path == "/test/audit?customer=1":
            rows = db.execute("SELECT event FROM audit WHERE customer = 1 ORDER BY rowid")
            return self.send_json(200, {"events": [row[0] for row in rows]})
        self.send_json(404, {})


def exercise(binary, mode, expected):
    with HTTPServer(("127.0.0.1", 0), Reference) as server:
        server.broken = mode == "baseline"
        server.db = sqlite3.connect(":memory:", check_same_thread=False)
        server.db.executescript("""
            CREATE TABLE customers (id INTEGER, name TEXT, email TEXT);
            INSERT INTO customers VALUES (1, 'Ada', 'ada@example.test');
            CREATE TABLE audit (customer INTEGER, event TEXT);
        """)
        thread = threading.Thread(target=server.serve_forever, args=(0.05,))
        thread.start()
        try:
            with subprocess.Popen(["node", HERE / "candidate.mjs", mode],
                                  stdout=subprocess.PIPE, text=True) as node:
                try:
                    port = int(node.stdout.readline())
                    result = subprocess.run([
                        binary, "compare", "--human", "--allow-writes",
                        "--reference", f"http://127.0.0.1:{server.server_port}",
                        "--candidate", f"http://127.0.0.1:{port}",
                        "--suite", HERE / "checks.json",
                    ], timeout=70)
                finally:
                    node.terminate()
        finally:
            server.shutdown()
            thread.join()
            server.db.close()
    print(f"{mode} exited {result.returncode}\n", flush=True)
    if result.returncode != expected:
        raise SystemExit(f"expected exit {expected}")


if __name__ == "__main__":
    for case, code in [("match", 0), ("status", 1), ("loss", 1), ("duplicate", 1), ("baseline", 2)]:
        exercise(sys.argv[1], case, code)
