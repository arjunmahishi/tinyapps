#!/usr/bin/env python3
"""tinyapps: serve AI-written HTML artifacts and apps; each app gets its own SQLite database.

Usage:
  tinyapps                         serve on TINYAPPS_PORT (default 8080)
  tinyapps delete apps <name>      delete an app page and its database
  tinyapps delete artifacts <name>
  tinyapps skill                   print the agent skill (SKILL.md)

Environment: TINYAPPS_HOME (default ~/tinyapps), TINYAPPS_HOST (default 0.0.0.0),
TINYAPPS_PORT, and TINYAPPS_HOSTS (comma-separated host names to serve besides IP
addresses and localhost).
"""

import json
import hashlib
import html
import ipaddress
import os
import re
import shutil
import sqlite3
import sys
import tempfile
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from importlib import resources
from pathlib import Path
from urllib.parse import urlsplit

HOME = Path(os.environ.get("TINYAPPS_HOME", Path.home() / "tinyapps"))
PORT = int(os.environ.get("TINYAPPS_PORT", "8080"))
NAME = re.compile(r"[a-z0-9][a-z0-9-]{0,62}")
HASH = re.compile(r"[0-9a-f]{64}")
CTYPE = re.compile(r"[\w.+-]+/[\w.+-]+")
KINDS = ("apps", "artifacts")
RESERVED_FOLDERS = {"apps", "artifacts", "data", "frame"}
MAX_BODY = 1_000_000
# IP addresses and localhost are always served; other names must be listed, so a
# DNS-rebinding page (attacker's name pointed at this machine) is refused.
ALLOWED_HOSTS = {h.strip().lower() for h in os.environ.get("TINYAPPS_HOSTS", "").split(",") if h.strip()} | {"localhost"}

SANDBOX = "allow-scripts allow-downloads"
POPUP_SANDBOX = SANDBOX + " allow-popups allow-popups-to-escape-sandbox"
FRAME_CSP = f"sandbox {SANDBOX}; connect-src 'none'; form-action 'none'"
FRAME_POPUP_CSP = f"sandbox {POPUP_SANDBOX}; connect-src 'none'; form-action 'none'"
ARTIFACT_CSP = f"sandbox {SANDBOX}; form-action 'none'"
# The host page relays SQL for whatever document sits in its iframe; a site that framed
# it could navigate that iframe to its own page and use the database.
HOST_CSP = "frame-ancestors 'none'"

SDK = """<script>
window.app = (() => {
  let next = 0;
  const pending = new Map();
  addEventListener("message", (e) => {
    if (e.source !== parent || !e.data || e.data.type !== "tinyapps:result") return;
    const p = pending.get(e.data.id);
    if (!p) return;
    pending.delete(e.data.id);
    if (e.data.error) p.reject(new Error(e.data.error));
    else p.resolve(e.data.result);
  });
  return {
    name: %(name)s,
    send(msg) {
      return new Promise((resolve, reject) => {
        const id = ++next;
        pending.set(id, { resolve, reject });
        parent.postMessage({ id, ...msg }, "*");
      });
    },
    sql(sql, params = []) {
      return this.send({ type: "tinyapps:sql", sql, params });
    },
    putBlob(blob) {
      return this.send({ type: "tinyapps:put-blob", blob });
    },
    deleteBlob(hash) {
      return this.send({ type: "tinyapps:delete-blob", hash });
    },
  };
})();
</script>
"""

HOST_PAGE = """<!doctype html>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%(title)s</title>
<style>html, body, iframe { margin: 0; border: 0; width: 100%%; height: 100%%; display: block; }</style>
<iframe sandbox="%(sandbox)s" allow="clipboard-write" src="/apps/%(title)s/frame"></iframe>
<script>
const frame = document.querySelector("iframe");
addEventListener("message", async (e) => {
  if (e.source !== frame.contentWindow || !e.data || !e.data.type?.startsWith("tinyapps:")) return;
  const { id } = e.data;
  const api = %(api)s;
  let url = api, init;
  if (e.data.type === "tinyapps:sql") {
    url += "/sql";
    init = { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ sql: e.data.sql, params: e.data.params }) };
  } else if (e.data.type === "tinyapps:put-blob") {
    url += "/blobs";
    init = { method: "POST", body: e.data.blob };
  } else if (e.data.type === "tinyapps:delete-blob") {
    url += "/blobs/" + e.data.hash;
    init = { method: "DELETE" };
  } else return;
  let reply;
  try {
    const res = await fetch(url, init);
    const body = await res.json();
    reply = res.ok ? { id, result: body.rows ?? body.hash } : { id, error: body.error || res.statusText };
  } catch (err) {
    reply = { id, error: String(err) };
  }
  frame.contentWindow.postMessage({ type: "tinyapps:result", ...reply }, "*");
});
</script>
"""


def parse_ref(ref):
    """Split '<folder/.../>name' into (folder_parts, item_name), or None if invalid."""
    parts = ref.split("/") if isinstance(ref, str) else list(ref)
    if not parts or any(not NAME.fullmatch(p) for p in parts):
        return None
    *folders, item = parts
    if item == "frame" or any(f in RESERVED_FOLDERS for f in folders):
        return None
    return tuple(folders), item


def page_path(kind, name):
    parsed = parse_ref(name)
    if not parsed:
        raise ValueError(f"invalid name: {name}")
    folders, item = parsed
    return HOME.joinpath("web", *folders, kind, f"{item}.html")


def db_path(name):
    parsed = parse_ref(name)
    if not parsed:
        raise ValueError(f"invalid name: {name}")
    folders, item = parsed
    if folders:
        return HOME.joinpath("web", *folders, "data", f"{item}.sqlite")
    return HOME / "data" / f"{item}.sqlite"


def page_exists(kind, name):
    return kind in KINDS and bool(parse_ref(name)) and page_path(kind, name).is_file()


def host_allowed(host):
    """Serve IP addresses, localhost and TINYAPPS_HOSTS names only."""
    try:
        name = urlsplit(f"//{host}").hostname
    except ValueError:
        return False
    if not name:
        return False
    try:
        ipaddress.ip_address(name)
        return True
    except ValueError:
        return name in ALLOWED_HOSTS


def allows_popups(page):
    """Allow explicitly opted-in apps to open user-clicked external links in tabs."""
    return '<meta name="tinyapps-permissions" content="allow-popups">' in page


def _deny_attach(action, *_):
    if action in (sqlite3.SQLITE_ATTACH, sqlite3.SQLITE_DETACH):
        return sqlite3.SQLITE_DENY
    return sqlite3.SQLITE_OK


def run_sql(name, sql, params):
    """Run one statement against the app's database and return its rows."""
    db_path(name).parent.mkdir(parents=True, exist_ok=True)
    con = sqlite3.connect(db_path(name), timeout=5)
    try:
        con.execute("PRAGMA journal_mode=WAL")
        con.set_authorizer(_deny_attach)
        con.row_factory = sqlite3.Row
        with con:
            return [dict(row) for row in con.execute(sql, params).fetchall()]
    finally:
        con.close()


def blob_dir(name):
    return db_path(name).with_suffix("") / "blobs"


def put_blob(name, stream, length, ctype):
    """Write a stream to the app's blob folder; the SHA-256 of its content is the reference."""
    folder = blob_dir(name)
    folder.mkdir(parents=True, exist_ok=True)
    digest = hashlib.sha256()
    with tempfile.NamedTemporaryFile(dir=folder, delete=False) as tmp:
        try:
            while length:
                chunk = stream.read(min(1_000_000, length))
                if not chunk:
                    raise OSError("upload ended early")
                digest.update(chunk)
                tmp.write(chunk)
                length -= len(chunk)
        except Exception:
            tmp.close()
            Path(tmp.name).unlink(missing_ok=True)
            raise
    ref = digest.hexdigest()
    Path(tmp.name).replace(folder / ref)
    (folder / f"{ref}.type").write_text(ctype if ctype and CTYPE.fullmatch(ctype) else "application/octet-stream")
    return ref


def inject(page, script):
    """Insert script at the start of <head>, else after the doctype, else at the top."""
    for pattern in (r"<head\b[^>]*>", r"<!doctype[^>]*>"):
        m = re.search(pattern, page, re.I)
        if m:
            return page[: m.end()] + script + page[m.end() :]
    return script + page


def _scan_dir(base, folder_parts):
    items = []
    for kind in KINDS:
        kind_dir = base / kind
        if kind_dir.is_dir():
            for p in sorted(kind_dir.glob("*.html")):
                if NAME.fullmatch(p.stem) and p.stem != "frame":
                    ref = "/".join((*folder_parts, p.stem))
                    items.append((kind, p.stem, ref))
    subfolders = []
    if base.is_dir():
        for child in sorted(base.iterdir()):
            if child.is_dir() and NAME.fullmatch(child.name) and child.name not in RESERVED_FOLDERS:
                subfolders.append(child)
    return items, subfolders


def discover():
    """Return (root_items, folders) where folders is [(folder_path, items), ...]."""
    web = HOME / "web"
    root_items, top_subfolders = _scan_dir(web, ())
    folders = []

    def walk(path, parts):
        items, subs = _scan_dir(path, parts)
        if items:
            folders.append(("/".join(parts), items))
        for sub in subs:
            walk(sub, (*parts, sub.name))

    for sub in top_subfolders:
        walk(sub, (sub.name,))
    return root_items, folders


ICON_APP = (
    '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" '
    'stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">'
    '<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/>'
    '<rect x="14" y="14" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/></svg>'
)
ICON_ARTIFACT = (
    '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" '
    'stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">'
    '<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/>'
    '<polyline points="14 2 14 8 20 8"/></svg>'
)
ICON_FOLDER = (
    '<svg class="folder-icon" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" '
    'stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">'
    '<path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/></svg>'
)
ICON_OPEN = (
    '<svg class="open" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" '
    'stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">'
    '<line x1="7" y1="17" x2="17" y2="7"/><polyline points="7 7 17 7 17 17"/></svg>'
)


def _render_card(kind, item, ref):
    icon = ICON_APP if kind == "apps" else ICON_ARTIFACT
    label = html.escape(item.replace("-", " ").title())
    return (
        f'<a class="item" href="/{kind}/{ref}"><span class="item-icon {kind}">{icon}</span>'
        f'<span class="item-copy"><strong>{label}</strong>'
        f'<small>/{kind}/{ref}</small></span>{ICON_OPEN}</a>'
    )


def listing():
    root_items, folders = discover()
    sections = []
    if folders:
        folder_blocks = []
        for folder_path, items in folders:
            folder_label = " / ".join(p.replace("-", " ").title() for p in folder_path.split("/"))
            cards = "".join(_render_card(k, item, ref) for k, item, ref in items)
            app_count = sum(1 for k, _, _ in items if k == "apps")
            art_count = len(items) - app_count
            parts = []
            if app_count:
                parts.append(f'{app_count} {"app" if app_count == 1 else "apps"}')
            if art_count:
                parts.append(f'{art_count} {"artifact" if art_count == 1 else "artifacts"}')
            summary = " · ".join(parts)
            folder_blocks.append(
                f'<div class="folder-group">'
                f'<div class="folder-head"><h3>{ICON_FOLDER}{html.escape(folder_label)}</h3>'
                f'<span class="count">{summary}</span></div>'
                f'<div class="grid">{cards}</div></div>'
            )
        sections.append(
            f'<section id="folders" class="collection"><div class="section-head"><h2>Folders</h2>'
            f'<span class="count">{len(folders)}</span></div>'
            f'<div class="folders-list">{"".join(folder_blocks)}</div></section>'
        )
    for kind in KINDS:
        items = [(k, item, ref) for k, item, ref in root_items if k == kind]
        title = kind.title()
        if items:
            body = f'<div class="grid">{"".join(_render_card(k, item, ref) for k, item, ref in items)}</div>'
        else:
            body = '<p class="empty">None</p>'
        sections.append(
            f'<section id="{kind}" class="collection"><div class="section-head"><h2>{title}</h2>'
            f'<span class="count">{len(items)}</span></div>{body}</section>'
        )
    template = resources.files("tinyapps").joinpath("library.html").read_text(encoding="utf-8")
    return template.replace("{{SECTIONS}}", "".join(sections))


def delete(kind, name):
    if kind not in KINDS or not parse_ref(name):
        sys.exit(f"invalid kind or name: {kind} {name}")
    page = page_path(kind, name)
    if not page.is_file():
        sys.exit(f"no such {kind[:-1]}: {name}")
    page.unlink()
    if kind == "apps":
        for suffix in ("", "-wal", "-shm"):
            Path(f"{db_path(name)}{suffix}").unlink(missing_ok=True)
        shutil.rmtree(db_path(name).with_suffix(""), ignore_errors=True)
    print(f"deleted {kind[:-1]} {name}")


class Handler(BaseHTTPRequestHandler):
    def send(self, status, body, ctype="text/html; charset=utf-8", csp=None):
        data = body.encode() if isinstance(body, str) else body
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        if csp:
            self.send_header("Content-Security-Policy", csp)
        self.end_headers()
        self.wfile.write(data)

    def send_json(self, status, obj):
        # SQLite values are JSON-ready except BLOBs, which are sent as hex strings.
        self.send(status, json.dumps(obj, default=bytes.hex), "application/json")

    def send_blob(self, path, ctype):
        """Stream a stored blob, honoring single byte-range requests for media clients."""
        try:
            size = path.stat().st_size
        except FileNotFoundError:
            return self.send_json(404, {"error": "not found"})

        start, end = 0, size - 1
        status = 200
        range_header = self.headers.get("Range", "")
        match = re.fullmatch(r"bytes=(\d*)-(\d*)", range_header.strip())
        if match:
            first, last = match.groups()
            if not first and not last:
                match = None
            elif not first:
                suffix = int(last)
                if suffix <= 0 or size == 0:
                    return self.send_range_error(size)
                start, end = max(0, size - suffix), size - 1
                status = 206
            else:
                start = int(first)
                end = min(int(last), size - 1) if last else size - 1
                if size == 0 or start >= size or end < start:
                    return self.send_range_error(size)
                status = 206

        length = max(0, end - start + 1) if size else 0
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(length))
        self.send_header("Accept-Ranges", "bytes")
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        if status == 206:
            self.send_header("Content-Range", f"bytes {start}-{end}/{size}")
        self.end_headers()

        try:
            with path.open("rb") as blob:
                blob.seek(start)
                remaining = length
                while remaining:
                    chunk = blob.read(min(64 * 1024, remaining))
                    if not chunk:
                        break
                    self.wfile.write(chunk)
                    remaining -= len(chunk)
        except (BrokenPipeError, ConnectionResetError):
            pass

    def send_range_error(self, size):
        self.send_response(416)
        self.send_header("Content-Range", f"bytes */{size}")
        self.send_header("Content-Length", "0")
        self.send_header("Accept-Ranges", "bytes")
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.end_headers()

    def parts(self):
        return urlsplit(self.path).path.strip("/").split("/")

    def do_GET(self):
        if not host_allowed(self.headers.get("Host", "")):
            return self.send_json(403, {"error": "unknown host"})
        match self.parts():
            case [""] | ["apps"] | ["artifacts"]:
                self.send(200, listing())
            case ["artifacts", *rest] if rest and page_exists("artifacts", rest):
                ref = "/".join(rest)
                self.send(200, page_path("artifacts", ref).read_bytes(), csp=ARTIFACT_CSP)
            case ["apps", *rest, "frame"] if rest and page_exists("apps", rest):
                ref = "/".join(rest)
                page = page_path("apps", ref).read_text(encoding="utf-8")
                csp = FRAME_POPUP_CSP if allows_popups(page) else FRAME_CSP
                self.send(200, inject(page, SDK % {"name": json.dumps(ref)}), csp=csp)
            case ["apps", *rest, "blobs", h] if rest and HASH.fullmatch(h) and page_exists("apps", rest):
                ref = "/".join(rest)
                path = blob_dir(ref) / h
                type_file = path.with_suffix(".type")
                ctype = type_file.read_text() if type_file.is_file() else "application/octet-stream"
                self.send_blob(path, ctype)
            case ["apps", *rest] if rest and page_exists("apps", rest):
                ref = "/".join(rest)
                page = page_path("apps", ref).read_text(encoding="utf-8")
                sandbox = POPUP_SANDBOX if allows_popups(page) else SANDBOX
                self.send(200, HOST_PAGE % {"title": ref, "api": json.dumps(f"/api/apps/{ref}"), "sandbox": sandbox},
                          csp=HOST_CSP)
            case _:
                self.send_json(404, {"error": "not found"})

    def do_POST(self):
        self.handle_api()

    def do_DELETE(self):
        self.handle_api()

    def handle_api(self):
        if not host_allowed(self.headers.get("Host", "")):
            return self.send_json(403, {"error": "unknown host"})
        match self.command, self.parts():
            case "POST", ["api", "apps", *rest, "sql"] if rest and page_exists("apps", rest):
                self.handle_sql("/".join(rest))
            case "DELETE", ["api", "apps", *rest, "blobs", h] if rest and HASH.fullmatch(h) and page_exists("apps", rest):
                if not self.from_host_page():
                    return
                path = blob_dir("/".join(rest)) / h
                if not path.is_file():
                    return self.send_json(404, {"error": "not found"})
                path.unlink()
                path.with_name(h + ".type").unlink(missing_ok=True)
                self.send_json(200, {"hash": h})
            case "POST", ["api", "apps", *rest, "blobs"] if rest and page_exists("apps", rest):
                if not self.from_host_page():
                    return
                length = int(self.headers.get("Content-Length") or 0)
                try:
                    self.send_json(200, {"hash": put_blob("/".join(rest), self.rfile, length, self.headers.get("Content-Type"))})
                except OSError as exc:
                    self.log_error("blob upload failed: %r", exc)
                    self.send_json(400, {"error": str(exc)})
            case _:
                self.send_json(404, {"error": "not found"})

    def from_host_page(self):
        """Only the host page may call the API; sandboxed pages send Origin "null". Compare
        hosts, not schemes, so it keeps working behind a TLS-terminating proxy."""
        if urlsplit(self.headers.get("Origin", "")).netloc != self.headers.get("Host"):
            self.send_json(403, {"error": "forbidden origin"})
            return False
        return True

    def handle_sql(self, name):
        if not self.from_host_page():
            return
        if not self.headers.get("Content-Type", "").startswith("application/json"):
            return self.send_json(415, {"error": "expected application/json"})
        try:
            length = int(self.headers.get("Content-Length") or 0)
            if not 0 <= length <= MAX_BODY:
                return self.send_json(413, {"error": "request too large"})
            body = json.loads(self.rfile.read(length))
            sql, params = body["sql"], body.get("params", [])
            if not isinstance(sql, str) or not isinstance(params, (list, dict)):
                raise ValueError("sql must be a string and params a list or object")
        except (ValueError, KeyError, TypeError) as exc:
            return self.send_json(400, {"error": f"bad request: {exc}"})
        try:
            self.send_json(200, {"rows": run_sql(name, sql, params)})
        except sqlite3.Error as exc:
            self.send_json(400, {"error": str(exc)})
        except Exception as exc:
            self.log_error("sql failed for %s: %r", name, exc)
            self.send_json(500, {"error": str(exc)})


def main():
    if sys.argv[1:2] == ["delete"] and len(sys.argv) == 4:
        return delete(sys.argv[2], sys.argv[3])
    if sys.argv[1:] == ["skill"]:
        return print(resources.files("tinyapps").joinpath("SKILL.md").read_text(), end="")
    if len(sys.argv) > 1:
        sys.exit(__doc__)
    for kind in KINDS:
        (HOME / "web" / kind).mkdir(parents=True, exist_ok=True)
    (HOME / "data").mkdir(parents=True, exist_ok=True)
    print(f"tinyapps serving {HOME} on :{PORT}", flush=True)
    host = os.environ.get("TINYAPPS_HOST", "0.0.0.0")
    ThreadingHTTPServer((host, PORT), Handler).serve_forever()


if __name__ == "__main__":
    main()
