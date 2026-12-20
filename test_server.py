"""End-to-end check for tinyapps/server.py, against a temporary content folder."""

import http.client
import json
import sqlite3
import tempfile
import threading
import unittest
from pathlib import Path
from http.server import ThreadingHTTPServer

from tinyapps import server


class TinyappsTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        server.HOME = Path(cls.tmp.name)
        for kind in server.KINDS:
            (server.HOME / "web" / kind).mkdir(parents=True)
        server.page_path("apps", "todo").write_text("<!doctype html><html><head><title>t</title></head><body>todo</body></html>")
        server.page_path("artifacts", "report").write_text("<h1>report</h1>")
        cls.httpd = ThreadingHTTPServer(("127.0.0.1", 0), server.Handler)
        cls.host = f"127.0.0.1:{cls.httpd.server_port}"
        threading.Thread(target=cls.httpd.serve_forever, daemon=True).start()

    @classmethod
    def tearDownClass(cls):
        cls.httpd.shutdown()
        cls.httpd.server_close()
        cls.tmp.cleanup()

    def request(self, method, path, body=None, headers=None):
        conn = http.client.HTTPConnection(self.host)
        conn.request(method, path, body=body, headers=headers or {})
        res = conn.getresponse()
        data = res.read().decode()
        conn.close()
        return res, data

    def sql(self, sql, params=(), app="todo", origin=None):
        headers = {"Content-Type": "application/json", "Origin": origin or f"http://{self.host}"}
        res, data = self.request("POST", f"/api/apps/{app}/sql", json.dumps({"sql": sql, "params": list(params)}), headers)
        return res.status, json.loads(data)

    def test_app_pages_and_sql(self):
        res, data = self.request("GET", "/apps/todo")
        self.assertEqual(res.status, 200)
        self.assertEqual(res.getheader("Content-Security-Policy"), "frame-ancestors 'none'")
        self.assertIn('<iframe sandbox="allow-scripts allow-downloads" allow="clipboard-write" src="/apps/todo/frame">', data)

        res, data = self.request("GET", "/apps/todo/frame")
        self.assertEqual(res.status, 200)
        self.assertIn("connect-src 'none'", res.getheader("Content-Security-Policy"))
        self.assertTrue(res.getheader("Content-Security-Policy").startswith("sandbox allow-scripts"))
        self.assertLess(data.index("<head>"), data.index("window.app"))
        self.assertLess(data.index("window.app"), data.index("<title>"))

        self.assertEqual(self.sql("CREATE TABLE IF NOT EXISTS todos (id INTEGER PRIMARY KEY, title TEXT)"), (200, {"rows": []}))
        status, body = self.sql("INSERT INTO todos (title) VALUES (?) RETURNING id", ["milk"])
        self.assertEqual(status, 200)
        new_id = body["rows"][0]["id"]

        # The agent writes to the database directly; the app sees it.
        with sqlite3.connect(server.db_path("todo"), timeout=5) as con:
            con.execute("INSERT INTO todos (title) VALUES ('eggs')")
        status, body = self.sql("SELECT title FROM todos WHERE id >= ? ORDER BY id", [new_id])
        self.assertEqual((status, body), (200, {"rows": [{"title": "milk"}, {"title": "eggs"}]}))
        self.assertEqual(self.sql("SELECT x'00ff' AS b"), (200, {"rows": [{"b": "00ff"}]}))

        # Foldered app uses web/<folder>/apps/<name>.html and web/<folder>/data/<name>.sqlite.
        folder_app = server.page_path("apps", "career/tracker")
        folder_app.parent.mkdir(parents=True, exist_ok=True)
        folder_app.write_text("<!doctype html><html><head><title>c</title></head><body>career</body></html>")
        self.addCleanup(lambda: server.delete("apps", "career/tracker") if folder_app.exists() else None)

        res, data = self.request("GET", "/apps/career/tracker")
        self.assertEqual(res.status, 200)
        self.assertIn('src="/apps/career/tracker/frame"', data)
        res, data = self.request("GET", "/apps/career/tracker/frame")
        self.assertEqual(res.status, 200)
        self.assertIn('name: "career/tracker"', data)
        self.assertEqual(self.sql("CREATE TABLE IF NOT EXISTS items (id INTEGER PRIMARY KEY)", app="career/tracker"), (200, {"rows": []}))
        self.assertEqual(server.db_path("career/tracker"), server.HOME / "web" / "career" / "data" / "tracker.sqlite")
        self.assertTrue(server.db_path("career/tracker").exists())

    def test_popup_permission_is_opt_in(self):
        server.page_path("apps", "popup").write_text(
            '<!doctype html><meta name="tinyapps-permissions" content="allow-popups">'
        )
        res, data = self.request("GET", "/apps/popup")
        self.assertEqual(res.status, 200)
        self.assertIn(
            '<iframe sandbox="allow-scripts allow-downloads allow-popups allow-popups-to-escape-sandbox"',
            data,
        )
        res, _ = self.request("GET", "/apps/popup/frame")
        self.assertEqual(res.status, 200)
        self.assertEqual(res.getheader("Content-Security-Policy"), server.FRAME_POPUP_CSP)

    def test_blobs(self):
        origin = {"Origin": f"http://{self.host}"}
        res, data = self.request("POST", "/api/apps/todo/blobs", b"\x00png", {**origin, "Content-Type": "image/png"})
        ref = server.hashlib.sha256(b"\x00png").hexdigest()
        self.assertEqual((res.status, json.loads(data)), (200, {"hash": ref}))
        res, data = self.request("GET", f"/apps/todo/blobs/{ref}")
        self.assertEqual((res.status, res.getheader("Content-Type"), data), (200, "image/png", "\x00png"))
        self.assertEqual(res.getheader("Accept-Ranges"), "bytes")

        res, data = self.request("GET", f"/apps/todo/blobs/{ref}", headers={"Range": "bytes=1-2"})
        self.assertEqual((res.status, data), (206, "pn"))
        self.assertEqual(res.getheader("Content-Range"), "bytes 1-2/4")
        self.assertEqual(res.getheader("Content-Length"), "2")

        res, data = self.request("GET", f"/apps/todo/blobs/{ref}", headers={"Range": "bytes=-2"})
        self.assertEqual((res.status, data), (206, "ng"))
        self.assertEqual(res.getheader("Content-Range"), "bytes 2-3/4")

        res, data = self.request("GET", f"/apps/todo/blobs/{ref}", headers={"Range": "bytes=4-"})
        self.assertEqual(res.status, 416)
        self.assertEqual(res.getheader("Content-Range"), "bytes */4")
        self.assertEqual(data, "")

        # Blobs belong to one app; a reference that is not a hash is refused.
        server.page_path("apps", "other").write_text("<p>o</p>")
        self.assertEqual(self.request("GET", f"/apps/other/blobs/{ref}")[0].status, 404)
        self.assertEqual(self.request("GET", f"/apps/todo/blobs/{ref}.type")[0].status, 404)
        self.assertEqual(self.request("POST", "/api/apps/todo/blobs", b"x", {"Origin": "null"})[0].status, 403)
        self.assertEqual(self.request("DELETE", f"/api/apps/todo/blobs/{ref}", headers=origin)[0].status, 200)
        self.assertEqual(self.request("GET", f"/apps/todo/blobs/{ref}")[0].status, 404)
        self.assertEqual(self.request("DELETE", f"/api/apps/todo/blobs/{ref}", headers=origin)[0].status, 404)

    def test_sql_errors(self):
        for sql in ("ATTACH DATABASE '/tmp/x.sqlite' AS x", "SELECT 1; SELECT 2", "SELEC nope"):
            with self.subTest(sql=sql):
                status, body = self.sql(sql)
                self.assertEqual(status, 400)
                self.assertIn("error", body)

    def test_api_rejects_other_callers(self):
        cases = [
            ("foreign origin", {"Origin": "http://evil.example", "Content-Type": "application/json"}, 403),
            ("sandboxed page", {"Origin": "null", "Content-Type": "application/json"}, 403),
            ("no origin", {"Content-Type": "application/json"}, 403),
            ("not json", {"Origin": f"http://{self.host}", "Content-Type": "text/plain"}, 415),
        ]
        for label, headers, want in cases:
            with self.subTest(label):
                res, _ = self.request("POST", "/api/apps/todo/sql", '{"sql": "SELECT 1"}', headers)
                self.assertEqual(res.status, want)
        # DNS rebinding: an unlisted name pointed at this machine.
        res, _ = self.request("POST", "/api/apps/todo/sql", '{"sql": "SELECT 1"}',
                              {"Host": "evil.example", "Origin": "http://evil.example", "Content-Type": "application/json"})
        self.assertEqual(res.status, 403)
        res, _ = self.request("GET", "/apps/todo", headers={"Host": "evil.example"})
        self.assertEqual(res.status, 403)
        # Artifacts have no database.
        self.assertEqual(self.sql("SELECT 1", app="report")[0], 404)

    def test_combined_collection_pages(self):
        folder_app = server.page_path("apps", "career/tracker")
        folder_art = server.page_path("artifacts", "career/notes")
        nested_art = server.page_path("artifacts", "career/eu/map")
        for p, body in ((folder_app, "<h1>t</h1>"), (folder_art, "<h1>n</h1>"), (nested_art, "<h1>m</h1>")):
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_text(body)
        self.addCleanup(lambda: [p.unlink(missing_ok=True) for p in (folder_app, folder_art, nested_art)])

        for path in ("/", "/apps", "/artifacts"):
            with self.subTest(path=path):
                res, data = self.request("GET", path)
                self.assertEqual(res.status, 200)
                self.assertIn('<section id="folders"', data)
                self.assertIn('<section id="apps"', data)
                self.assertIn('<section id="artifacts"', data)
                self.assertIn('href="/apps/todo"', data)
                self.assertIn('href="/artifacts/report"', data)
                self.assertIn('href="/apps/career/tracker"', data)
                self.assertIn('href="/artifacts/career/notes"', data)
                self.assertIn('href="/artifacts/career/eu/map"', data)
                self.assertIn("Career / Eu", data)

    def test_artifact(self):
        res, data = self.request("GET", "/artifacts/report")
        self.assertEqual(res.status, 200)
        self.assertEqual(data, "<h1>report</h1>")
        self.assertTrue(res.getheader("Content-Security-Policy").startswith("sandbox allow-scripts"))
        self.assertIn("report", self.request("GET", "/artifacts")[1])

    def test_nothing_else_is_served(self):
        self.sql("SELECT 1")  # make sure the database file exists
        for path in ("/apps/todo.sqlite", "/data/todo.sqlite", "/apps/../data/todo.sqlite", "/web/apps/todo.html",
                     "/apps/todo.html", "/apps/Bad_Name", "/artifacts/todo", "/apps/report", "/artifacts/report/frame",
                     "/apps/data/todo", "/apps/apps/todo", "/apps/frame", "/apps/career/frame",
                     "/apps/career/data/tracker.sqlite", "/web/career/data/tracker.sqlite"):
            with self.subTest(path=path):
                self.assertEqual(self.request("GET", path)[0].status, 404)

    def test_delete(self):
        server.page_path("apps", "gone").write_text("<p>bye</p>")
        self.sql("CREATE TABLE t (x)", app="gone")
        self.request("POST", "/api/apps/gone/blobs", b"x", {"Origin": f"http://{self.host}"})
        self.assertTrue(server.db_path("gone").exists())
        server.delete("apps", "gone")
        self.assertFalse(server.page_path("apps", "gone").exists())
        self.assertFalse(list(server.db_path("gone").parent.glob("gone.sqlite*")))
        self.assertFalse(server.blob_dir("gone").exists())

        folder_gone = server.page_path("apps", "tmp/gone")
        folder_gone.parent.mkdir(parents=True, exist_ok=True)
        folder_gone.write_text("<p>bye</p>")
        self.sql("CREATE TABLE t (x)", app="tmp/gone")
        self.assertTrue(server.db_path("tmp/gone").exists())
        server.delete("apps", "tmp/gone")
        self.assertFalse(folder_gone.exists())
        self.assertFalse(list(server.db_path("tmp/gone").parent.glob("gone.sqlite*")))

        server.page_path("artifacts", "old").write_text("<p>old</p>")
        server.delete("artifacts", "old")
        self.assertFalse(server.page_path("artifacts", "old").exists())

        for kind, name in (("apps", "../todo"), ("pages", "todo"), ("apps", "missing"), ("apps", "data/x"), ("apps", "a/frame")):
            with self.subTest(kind=kind, name=name), self.assertRaises(SystemExit):
                server.delete(kind, name)


if __name__ == "__main__":
    unittest.main()
