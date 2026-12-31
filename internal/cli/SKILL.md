---
name: tinyapps
description: Create, update and delete single-file HTML apps (with a SQLite database) and static artifacts served by tinyapps.
---
# tinyapps

Base URL: `<TINYAPPS_BASE_URL>`. If this is a placeholder, ask the user for the URL they open tinyapps at and replace it in this file. Paths below assume the default data directory, `~/tinyapps`. If the service sets `TINYAPPS_HOME`, use that directory instead.

- App (saves data): `~/tinyapps/web/apps/<name>.html` → `<base>/apps/<name>`
- Artifact (static): `~/tinyapps/web/artifacts/<name>.html` → `<base>/artifacts/<name>`
- Database: `~/tinyapps/data/<name>.sqlite`, apps only, never served. Read or write it directly with the `sqlite3` CLI.
- Folders (optional, nestable; group apps and artifacts together):
  - `~/tinyapps/web/<folder>/apps/<name>.html` → `<base>/apps/<folder>/<name>` (DB: `~/tinyapps/web/<folder>/data/<name>.sqlite`)
  - `~/tinyapps/web/<folder>/artifacts/<name>.html` → `<base>/artifacts/<folder>/<name>`
- Each segment matches `^[a-z0-9][a-z0-9-]{0,62}$` (folder segments cannot be `apps`, `artifacts`, `data`, or `frame`; item names cannot be `frame`). Writing a file publishes it.

## Find existing pages
Run `tinyapps list` (or `tinyapps list apps` / `tinyapps list artifacts`) on the machine that stores the pages. It prints each page’s kind, name (including folders), and absolute HTML file path without starting the server. If the service uses a custom `TINYAPPS_HOME`, make sure the CLI uses the same value.

Use `tinyapps --help` for available commands and `tinyapps <command> --help` for command usage.

## Sandbox
Pages are one self-contained HTML file (inline or CDN CSS/JS). No storage, cookies or dialogs.
Popups are off; for apps that open user-clicked links in new tabs, add exactly `<meta name="tinyapps-permissions" content="allow-popups">`.
Apps can't make network requests; artifacts can't reach `/api`.

## Data
`await app.sql(sql, params)` runs one statement and returns rows. Use `?` params. BLOBs come back as hex strings.
The app and you may write at the same time; keep transactions short.

## Files
`const hash = await app.putBlob(file)` stores a `File` or `Blob` beside the database and returns its SHA-256; no size limit. Serve it at `<base>/apps/<name>/blobs/<hash>` (for example in `<img src>`). Blob GETs support single HTTP byte ranges (`206 Partial Content`, `Content-Range`, `Accept-Ranges: bytes`) for audio/video streaming and seeking. `await app.deleteBlob(hash)` removes it. Keep filenames and other metadata in SQLite.

## Screenshots
Use `tinyapps screenshot apps <name>` (or `artifacts`) to see your work. It renders the page in headless Chrome, saves full-page PNGs in the current directory or the optional `dir` argument, and prints each file path. Pass `--size 390x844,1440x900` (or repeat `--size`; defaults to 390x844, 768x1024, and 1440x900) to choose resolutions. Open the PNGs to check layout, overflow, and responsive breakpoints. Requires Google Chrome or Chromium on the machine.

## Delete (only when asked; permanent)
`tinyapps delete apps <name>` or `tinyapps delete artifacts <name>` (use `<folder>/<name>` for foldered items).

## Check
`curl -so /dev/null -w '%{http_code}' http://127.0.0.1:8080/<apps|artifacts>/<name>` → 200. Service: `systemctl --user status tinyapps`.
