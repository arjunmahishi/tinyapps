# tinyapps

An extremely minimal, self-hosted, stateful app builder your agents can use.

Ask your agent for a tool. It writes one HTML file, and if the app needs to
remember things, a SQLite database next to it. The page is live at a URL on
your own machine as soon as the file exists. No framework, no build step, no
deploy: just a single server binary and a skill that teaches your agent the
rules.

- **Apps** at `/apps/<name>`: an HTML page with its own SQLite database and blob storage.
- **Artifacts** at `/artifacts/<name>`: a static page (report, chart, mockup).
- **Folders**: group related apps and artifacts into nested folders; the homepage at `/` lists everything by folder.

## Run it

To install from source, clone this repo and run the following from the checkout
with Go 1.26 or newer. Make sure your Go bin directory (`$GOBIN`, or
`$(go env GOPATH)/bin` by default) is on your `PATH`.

```bash
go install ./cmd/tinyapps
tinyapps        # serves ~/tinyapps on :8080
```

Open `http://localhost:8080/` to see the homepage listing your apps, artifacts,
and folders.

Then give your agent the skill, printed by `tinyapps skill`. For Hermes:

```bash
f=~/.hermes/skills/productivity/tinyapps/SKILL.md
mkdir -p "${f%/*}" && [ -e "$f" ] || tinyapps skill > "$f"
```

The agent asks for your base URL on first use. It refines its copy of the
skill over time, so the command above never overwrites it. After upgrading
tinyapps, compare your copy with the output of `tinyapps skill` and merge any
changes by hand. The skill is plain Markdown, so any agent that can write files
can use it.

> **tinyapps has no login.** Anyone who can reach it can open every page and
> read or change every app's data. Keep it on a trusted network or behind an
> authenticating proxy.

## Organizing and publishing

Code and content are separate: this repo is the server; your pages, databases,
and files live in `~/tinyapps/` and never end up in git. Saving an HTML file
publishes it immediately and adds it to the homepage at `/`.

Top-level apps live at `~/tinyapps/web/apps/<name>.html` (database at
`~/tinyapps/data/<name>.sqlite`) and artifacts at
`~/tinyapps/web/artifacts/<name>.html`. You can also group related items under
nested folders—for example, a `projects` folder:

| File on disk | URL |
| --- | --- |
| `~/tinyapps/web/projects/apps/tracker.html` | `/apps/projects/tracker` |
| `~/tinyapps/web/projects/data/tracker.sqlite` | *(not served; SQLite DB for `tracker`)* |
| `~/tinyapps/web/projects/artifacts/report.html` | `/artifacts/projects/report` |

Artifacts are static pages: they run in a sandbox without the app data API and
cannot call `/api`.

## Configuration and CLI

| Environment variable | Default | Purpose |
| --- | --- | --- |
| `TINYAPPS_HOME` | `~/tinyapps` | Directory for pages, databases, and blobs |
| `TINYAPPS_HOST` | `0.0.0.0` | Network interface to bind |
| `TINYAPPS_PORT` | `8080` | Port to listen on |
| `TINYAPPS_HOSTS` | *(empty)* | Comma-separated hostnames to accept in the `Host` header |
| `TINYAPPS_BASE_PATH` | *(empty)* | URL path prefix, e.g. `/tinyapps`; empty serves at `/` |

`TINYAPPS_HOST` controls which network interface the server binds to;
`TINYAPPS_HOSTS` controls which hostnames it answers. IP addresses and
`localhost` are always accepted, while other hostnames are refused (`403`) to
block DNS rebinding. To reach tinyapps through a proxy, tunnel, or LAN hostname,
list the name: `TINYAPPS_HOSTS=apps.example.com tinyapps`.

The host page also sends `frame-ancestors 'none'` so other sites cannot embed
it, and `/api` checks `Origin` against `Host` so only the host page can relay
SQL and blob requests.

| Command | Purpose |
| --- | --- |
| `tinyapps` | Start the server |
| `tinyapps skill` | Print the agent skill as Markdown |
| `tinyapps list [apps\|artifacts]` | List published pages and their absolute HTML file paths, optionally filtered by type |
| `tinyapps screenshot <apps\|artifacts> <name> [dir] [--size WxH[,WxH...]]` | Capture full-page PNG screenshots in headless Chrome, saving them in `dir` (default: current directory) and printing their paths. Use `--size` (comma-separated or repeated) to choose resolutions; defaults to 390x844, 768x1024, and 1440x900. Requires Chrome or Chromium |
| `tinyapps delete <apps\|artifacts> <name>` | Permanently delete a page and its data, including an app’s SQLite database and stored blobs. Use `<folder>/<name>` for a nested page |
| `tinyapps version` | Show the release tag or `dev`, plus the short commit hash and UTC commit date when available |
| `tinyapps --help` | List available commands |
| `tinyapps <command> --help` | Show usage for a command |

### Serving under a Caddy path prefix

Set `TINYAPPS_BASE_PATH=/tinyapps` and include the public hostname in
`TINYAPPS_HOSTS`. Inside the existing Caddy site block, add:

```caddyfile
@tinyapps path /tinyapps /tinyapps/*
handle @tinyapps {
    reverse_proxy 127.0.0.1:8080
}
```

Use the port tinyapps listens on. Forward the path unchanged: don't use
`handle_path`, which strips the prefix. Open `/tinyapps/` for the library.
The configured prefix must start with `/` and have no trailing slash; it is a
path, not a full URL. Old, unprefixed URLs no longer work, and any such URLs
hard-coded in app or artifact HTML must be updated. Files and data stay put.

## How it works

![How tinyapps works](docs/how-it-works.png)
*SQL request flow between the browser, the tinyapps server, and your agent.*

- The browser loads a host page that runs your app's HTML in a sandboxed iframe.
  The iframe's CSP blocks `fetch`/XHR requests (`connect-src 'none'`) and form
  submissions (`form-action 'none'`); the app talks to the server through
  `window.app`, which the host page relays over `postMessage`.
- **SQLite**: `await app.sql(sql, params)` runs one statement against the app's
  database. The server picks the database from the app name in the URL, never
  from the request, blocks `ATTACH`/`DETACH`, and never serves `.sqlite` files
  over HTTP. Your agent can also read and write the database directly with
  `sqlite3` (WAL mode).
- **Blob storage**: Apps can store, retrieve, and delete blobs.
- **Permissions**: apps allow downloads and clipboard writes by default, and can
  opt into opening external links in new tabs. See
  [`internal/cli/SKILL.md`](internal/cli/SKILL.md)
  for the full API, naming rules, and popup opt-in syntax.

## How I use it

This is my setup, not a requirement. Any agent, machine or proxy works.

![My setup](docs/my-setup.png)

- **Machine**: a 10-year-old Dell Inspiron 3541 laptop (AMD A6-6310, 4 GB
  RAM, spinning 500 GB disk) running Debian 13.
- **Agent**: [Hermes Agent](https://github.com/NousResearch/hermes-agent). I
  ask it for apps from chat; it writes them and replies with the link.
- **Service**: a systemd user unit tied to Hermes, so it
  starts and stops with the agent.
- **Remote access**: a Cloudflare Tunnel publishes it on a subdomain, with
  Cloudflare Access (Google login, my email only) in front. At home I also
  reach it directly over the LAN.

## Alternatives

There are plenty, and most do far more. Pick tinyapps only if you want it
small, on your own hardware, and driven by your own agent.

- **[Claude Artifacts](https://support.anthropic.com/en/articles/9487310-what-are-artifacts-and-how-do-i-use-them) / [ChatGPT Canvas](https://openai.com/index/introducing-canvas/)**: pages and small apps the assistant builds inside a chat. Hosted by the vendor and tied to their chat product.
- **[Lovable](https://lovable.dev), [Bolt.new](https://bolt.new), [v0](https://v0.app), [Replit Agent](https://replit.com/products/agent)**: describe an app and get a complete full-stack project, built and hosted on their cloud.
- **[Val Town](https://www.val.town)**: a hosted platform that instantly deploys small TypeScript apps and APIs, with built-in SQLite. Made for people and their agents.
- **[PocketBase](https://pocketbase.io)**: an open-source backend in one file (database, auth, file storage, admin UI) that you self-host. You or your agent still build and serve the frontend.
