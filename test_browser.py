"""End-to-end check in a real browser, against the real server.

Run with: make test-browser   (needs Google Chrome)
"""

import hashlib
import json
import tempfile
import threading
import unittest
from pathlib import Path
from http.server import ThreadingHTTPServer

from playwright.sync_api import expect, sync_playwright

from tinyapps import server

# A 1x1 transparent PNG.
PNG = bytes.fromhex(
    "89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c63f8"
    "ffff3f0300050001ff5ac4ae0000000049454e44ae426082"
)

APP = """<!doctype html>
<meta charset="utf-8">
<input type="file" id="file">
<button id="delete">delete</button>
<img id="image" alt="">
<output id="out"></output>
<script>
const out = document.querySelector("#out");
const image = document.querySelector("#image");
let hash;
document.querySelector("#file").onchange = async (e) => {
  try {
    hash = await app.putBlob(e.target.files[0]);
  } catch (err) {
    out.textContent = `error: ${err.message}`;
    return;
  }
  image.onload = () => (out.textContent = JSON.stringify({ hash, width: image.naturalWidth }));
  image.src = `/apps/${app.name}/blobs/${hash}`;
};
document.querySelector("#delete").onclick = async () => {
  await app.deleteBlob(hash);
  image.onerror = () => (out.textContent = "deleted");
  image.src = `/apps/${app.name}/blobs/${hash}?again`;  // the first URL is cached
};
</script>
"""


class BrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        server.HOME = Path(cls.tmp.name)
        for kind in server.KINDS:
            (server.HOME / "web" / kind).mkdir(parents=True)
        server.page_path("apps", "files").write_text(APP)
        cls.httpd = ThreadingHTTPServer(("127.0.0.1", 0), server.Handler)
        threading.Thread(target=cls.httpd.serve_forever, daemon=True).start()
        cls.url = f"http://127.0.0.1:{cls.httpd.server_port}"

    @classmethod
    def tearDownClass(cls):
        cls.httpd.shutdown()
        cls.httpd.server_close()
        cls.tmp.cleanup()

    def test_upload_show_and_delete_a_file(self):
        with sync_playwright() as p, p.chromium.launch(channel="chrome") as browser:
            page = browser.new_page()
            # Keep what the browser did, so a failure shows why instead of only timing out.
            log = []
            page.on("console", lambda m: log.append(f"console {m.type}: {m.text}"))
            page.on("pageerror", lambda e: log.append(f"page error: {e}"))
            page.on("requestfailed", lambda r: log.append(f"request failed: {r.url} {r.failure}"))
            page.on("request", lambda r: log.append(f"request: {r.method} {r.url}"))
            page.goto(f"{self.url}/apps/files")
            frame = page.frame_locator("iframe")
            out = frame.locator("#out")
            try:
                frame.locator("#file").set_input_files({"name": "dot.png", "mimeType": "image/png", "buffer": PNG})
                expect(out).not_to_have_text("")
            except AssertionError:
                self.fail(f"app output: {out.text_content()!r}\n" + "\n".join(log))
            self.assertRegex(out.text_content(), r'^\{', "\n".join(log))
            result = json.loads(out.text_content())
            self.assertEqual(result, {"hash": hashlib.sha256(PNG).hexdigest(), "width": 1})

            try:
                frame.locator("#delete").click()
                expect(out).to_have_text("deleted")
            except AssertionError:
                self.fail(f"app output: {out.text_content()!r}\n" + "\n".join(log))
            path = Path(f"{server.HOME}/data/files/blobs/{result['hash']}")
            self.assertFalse(path.exists())
            self.assertFalse(Path(f"{path}.type").exists())


if __name__ == "__main__":
    unittest.main()
