package testharness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	_ "modernc.org/sqlite"
)

func seedPage(t *testing.T, server *Server, kind, ref, body string) {
	t.Helper()
	parts := strings.Split(ref, "/")
	name := parts[len(parts)-1]
	var directories []string
	directories = append(directories, server.Home, "web")
	directories = append(directories, parts[:len(parts)-1]...)
	directories = append(directories, kind, name+".html")
	path := filepath.Join(directories...)
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o666); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryDiscoversAndListsPages(t *testing.T) {
	server := startServer(t)
	seedPage(t, server, "apps", "todo", "<p>todo</p>")
	seedPage(t, server, "artifacts", "report", "<p>report</p>")
	seedPage(t, server, "apps", "career/tracker", "<p>tracker</p>")
	seedPage(t, server, "artifacts", "career/eu/map", "<p>map</p>")
	seedPage(t, server, "apps", "ignore-me/Bad_Name", "<p>bad</p>")
	seedPage(t, server, "apps", "ignore-me/.", "<p>bad</p>")
	seedPage(t, server, "apps", "ignore-me/frame", "<p>frame</p>")
	seedPage(t, server, "artifacts", "data/secret", "<p>secret</p>")

	for _, route := range []string{"/", "/apps", "/artifacts"} {
		response := server.Get(t, route)
		if response.Status != 200 {
			t.Fatalf("GET %s = %d", route, response.Status)
		}
		body := string(response.Body)
		for _, expected := range []string{
			`<link rel="icon" type="image/svg+xml" href="/favicon.svg">`,
			`<img class="brand-mark" src="/favicon.svg" alt="">`,
			`<section id="folders"`, `<section id="apps"`, `<section id="artifacts"`,
			`href="/apps/todo"`, `href="/artifacts/report"`,
			`href="/apps/career/tracker"`, `href="/artifacts/career/eu/map"`,
			`Career / Eu`, `>2</span>`, `>1 app</span>`, `>1 artifact</span>`,
		} {
			if !strings.Contains(body, expected) {
				t.Errorf("GET %s missing %q", route, expected)
			}
		}
		for _, rejected := range []string{"Bad_Name", `href="/apps/ignore-me/frame"`, "secret"} {
			if strings.Contains(body, rejected) {
				t.Errorf("GET %s unexpectedly contains %q", route, rejected)
			}
		}
	}

	icon := server.Get(t, "/favicon.svg")
	if icon.Status != http.StatusOK || icon.Header.Get("Content-Type") != "image/svg+xml" || !bytes.HasPrefix(icon.Body, []byte("<svg ")) {
		t.Errorf("unexpected favicon: status=%d headers=%v body=%q", icon.Status, icon.Header, icon.Body)
	}

	server.Stop()
	env := map[string]string{"TINYAPPS_HOME": server.Home, "TINYAPPS_PORT": "not-a-port"}
	appRows := [][]string{
		{"apps", "todo", filepath.Join(server.Home, "web", "apps", "todo.html")},
		{"apps", "career/tracker", filepath.Join(server.Home, "web", "career", "apps", "tracker.html")},
	}
	artifactRows := [][]string{
		{"artifacts", "report", filepath.Join(server.Home, "web", "artifacts", "report.html")},
		{"artifacts", "career/eu/map", filepath.Join(server.Home, "web", "career", "eu", "artifacts", "map.html")},
	}
	for _, tt := range []struct {
		name string
		args []string
		rows [][]string
	}{
		{"all", []string{"list"}, [][]string{appRows[0], artifactRows[0], appRows[1], artifactRows[1]}},
		{"apps", []string{"list", "apps"}, appRows},
		{"artifacts", []string{"list", "artifacts"}, artifactRows},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := runProcess(t, 5*time.Second, env, tt.args...)
			if result.ExitCode != 0 || result.Stderr != "" {
				t.Fatalf("list failed: %+v", result)
			}
			lines := strings.Split(strings.TrimSuffix(result.Stdout, "\n"), "\n")
			if !slices.Equal(strings.Fields(lines[0]), []string{"KIND", "NAME", "FILE"}) || len(lines) != len(tt.rows)+1 {
				t.Fatalf("unexpected list table: %q", result.Stdout)
			}
			for i, row := range tt.rows {
				line := lines[i+1]
				nameCol, fileCol := strings.Index(lines[0], "NAME"), strings.Index(lines[0], "FILE")
				if len(line) < fileCol || strings.TrimSpace(line[:nameCol]) != row[0] ||
					strings.TrimSpace(line[nameCol:fileCol]) != row[1] || line[fileCol:] != row[2] {
					t.Errorf("row %d = %q, want aligned columns %q", i+1, line, row)
				}
			}
		})
	}
	assertFailed(t, runProcess(t, 5*time.Second, env, "list", "pages"))
}

func TestLibraryEmptyState(t *testing.T) {
	server := startServer(t)
	body := string(server.Get(t, "/").Body)
	if strings.Count(body, `<p class="empty">None</p>`) != 2 {
		t.Errorf("empty library should list both empty sections")
	}
	if strings.Contains(body, `id="folders"`) {
		t.Errorf("empty library should have no folders section")
	}

	home := filepath.Join(t.TempDir(), "new-home")
	result := runProcess(t, 5*time.Second, map[string]string{"TINYAPPS_HOME": home}, "list")
	if result.ExitCode != 0 || result.Stderr != "" || result.Stdout != "KIND  NAME  FILE\n" {
		t.Errorf("unexpected list for a missing home: %+v", result)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("list created configured home %s (stat error: %v)", home, err)
	}
}

func TestArtifactServedWithoutWrapper(t *testing.T) {
	server := startServer(t)
	page := "<h1>report</h1>\n"
	seedPage(t, server, "artifacts", "report", page)
	response := server.Get(t, "/artifacts/report?raw=1")
	if response.Status != 200 {
		t.Fatalf("artifact status = %d", response.Status)
	}
	if string(response.Body) != page {
		t.Errorf("artifact body = %q", response.Body)
	}
	assertHeaders(t, response, "sandbox allow-scripts allow-downloads; form-action 'none'")

	marked := `<meta name="tinyapps-permissions" content="allow-popups"><p>report</p>`
	seedPage(t, server, "artifacts", "marked", marked)
	response = server.Get(t, "/artifacts/marked")
	if string(response.Body) != marked {
		t.Errorf("artifact body changed: %q", response.Body)
	}
	assertHeaders(t, response, "sandbox allow-scripts allow-downloads; form-action 'none'")
}

func TestAppHostAndFrameRoutes(t *testing.T) {
	for name, prefix := range map[string]string{"root": "", "prefix": "/services/tinyapps"} {
		t.Run(name, func(t *testing.T) {
			server := launchServer(t, map[string]string{
				"TINYAPPS_HOME":      filepath.Join(t.TempDir(), "home"),
				"TINYAPPS_HOST":      "127.0.0.1",
				"TINYAPPS_PORT":      strconv.Itoa(freePort(t)),
				"TINYAPPS_BASE_PATH": prefix,
			})
			seedPage(t, server, "apps", "career/tracker", "<p>tracker</p>")

			host := server.Get(t, prefix+"/apps/career/tracker")
			if host.Status != 200 {
				t.Fatalf("host status = %d", host.Status)
			}
			assertHeaders(t, host, "frame-ancestors 'none'")
			body := string(host.Body)
			for _, expected := range []string{
				`<iframe sandbox="allow-scripts allow-downloads" allow="clipboard-write" src="` + prefix + `/apps/career/tracker/frame"></iframe>`,
				`const api = "` + prefix + `/api/apps/career/tracker";`,
				`<title>career/tracker</title>`,
				`<link rel="icon" type="image/svg+xml" href="` + prefix + `/favicon.svg">`,
			} {
				if !strings.Contains(body, expected) {
					t.Errorf("host page missing %q", expected)
				}
			}

			frame := server.Get(t, prefix+"/apps/career/tracker/frame")
			if frame.Status != 200 {
				t.Fatalf("frame status = %d", frame.Status)
			}
			assertHeaders(t, frame, "sandbox allow-scripts allow-downloads; connect-src 'none'; form-action 'none'")
			body = string(frame.Body)
			for _, expected := range []string{`name: "career/tracker"`, `<p>tracker</p>`, `window.app`} {
				if !strings.Contains(body, expected) {
					t.Errorf("frame missing %q", expected)
				}
			}

			if prefix == "" {
				return
			}
			artifact := `<h1>map</h1>`
			seedPage(t, server, "artifacts", "career/eu/map", artifact)
			for _, suffix := range []string{"/", "/apps", "/artifacts"} {
				library := server.Get(t, prefix+suffix)
				if library.Status != http.StatusOK {
					t.Fatalf("library %s status = %d", suffix, library.Status)
				}
				for _, link := range []string{
					`class="brand" href="` + prefix + `/"`,
					`rel="icon" type="image/svg+xml" href="` + prefix + `/favicon.svg"`,
					`class="brand-mark" src="` + prefix + `/favicon.svg"`,
					`href="` + prefix + `/apps/career/tracker"`,
					`href="` + prefix + `/artifacts/career/eu/map"`,
				} {
					if !bytes.Contains(library.Body, []byte(link)) {
						t.Errorf("library %s missing %s", suffix, link)
					}
				}
			}
			if res := server.Get(t, prefix+"/artifacts/career/eu/map"); res.Status != http.StatusOK || string(res.Body) != artifact {
				t.Errorf("artifact status = %d, body = %q", res.Status, res.Body)
			}
			if res := server.Get(t, prefix+"/favicon.svg"); res.Status != http.StatusOK || res.Header.Get("Content-Type") != "image/svg+xml" || !bytes.HasPrefix(res.Body, []byte("<svg ")) {
				t.Errorf("favicon status = %d, headers = %v", res.Status, res.Header)
			}
			if res := server.Get(t, prefix+"?view=all"); (res.Status != http.StatusTemporaryRedirect && res.Status != http.StatusMovedPermanently) || res.Header.Get("Location") != prefix+"/?view=all" {
				t.Errorf("mount redirect status = %d, Location = %q", res.Status, res.Header.Get("Location"))
			}
			for _, route := range []string{"/", "/favicon.svg", "/apps/career/tracker", "/artifacts/career/eu/map", "/api/apps/career/tracker/sql", prefix + "-other/"} {
				if res := server.Get(t, route); res.Status != http.StatusNotFound {
					t.Errorf("GET %s = %d, want 404", route, res.Status)
				}
			}
		})
	}
}

func TestFrameSdkInjectionPosition(t *testing.T) {
	server := startServer(t)
	cases := map[string]struct {
		page   string
		prefix string
	}{
		"head":     {"<!doctype html><HEAD lang=\"en\"><meta charset=\"utf-8\"></HEAD>", `<!doctype html><HEAD lang="en"><script>`},
		"doctype":  {"<!DOCTYPE html><p>hi</p>", "<!DOCTYPE html><script>"},
		"fragment": {"<p>hi</p>", "<script>"},
	}
	for name, tc := range cases {
		seedPage(t, server, "apps", name, tc.page)
		response := server.Get(t, "/apps/"+name+"/frame")
		if response.Status != 200 {
			t.Fatalf("%s: status = %d", name, response.Status)
		}
		if !strings.HasPrefix(string(response.Body), tc.prefix) {
			t.Errorf("%s: injected script at wrong position: %.60q", name, response.Body)
		}
	}
}

func TestPopupPermissionIsOptIn(t *testing.T) {
	server := startServer(t)
	marked := `<meta name="tinyapps-permissions" content="allow-popups"><p>links</p>`
	seedPage(t, server, "apps", "links", marked)
	seedPage(t, server, "apps", "plain", "<p>plain</p>")

	host := server.Get(t, "/apps/links")
	if !strings.Contains(string(host.Body), `sandbox="allow-scripts allow-downloads allow-popups allow-popups-to-escape-sandbox"`) {
		t.Errorf("opt-in host page lacks popup sandbox permission")
	}
	assertHeaders(t, host, "frame-ancestors 'none'")
	frame := server.Get(t, "/apps/links/frame")
	assertHeaders(t, frame, "sandbox allow-scripts allow-downloads allow-popups allow-popups-to-escape-sandbox; connect-src 'none'; form-action 'none'")

	plainHost := server.Get(t, "/apps/plain")
	if strings.Contains(string(plainHost.Body), "allow-popups") {
		t.Errorf("host page grants popups without opt-in")
	}
	assertHeaders(t, plainHost, "frame-ancestors 'none'")
	plainFrame := server.Get(t, "/apps/plain/frame")
	assertHeaders(t, plainFrame, "sandbox allow-scripts allow-downloads; connect-src 'none'; form-action 'none'")
}

func TestHostValidation(t *testing.T) {
	server := launchServer(t, map[string]string{
		"TINYAPPS_HOME":  filepath.Join(t.TempDir(), "home"),
		"TINYAPPS_HOST":  "127.0.0.1",
		"TINYAPPS_PORT":  strconv.Itoa(freePort(t)),
		"TINYAPPS_HOSTS": "Apps.Example.com, other.example",
	})
	seedPage(t, server, "apps", "todo", "<p>todo</p>")

	allowed := []string{
		"127.0.0.1", "127.0.0.1:" + strconv.Itoa(server.Port), "localhost", "LOCALHOST:80",
		"[::1]", "apps.example.com", "APPS.EXAMPLE.COM:" + strconv.Itoa(server.Port), "other.example",
	}
	for _, host := range allowed {
		for _, path := range []string{"/", "/apps/todo"} {
			response := server.Request(t, "GET", path, nil, map[string]string{"Host": host})
			if response.Status != 200 {
				t.Errorf("Host %q GET %s = %d, want 200", host, path, response.Status)
			}
		}
	}
	denied := []string{"evil.example", "localhost.evil.example", "127.0.0.1@evil.example", "evil.example:80"}
	for _, host := range denied {
		response := server.Request(t, "GET", "/", nil, map[string]string{
			"Host": host, "X-Forwarded-Host": "apps.example.com",
		})
		if response.Status != 403 || !bytes.Contains(response.Body, []byte(`"unknown host"`)) {
			t.Errorf("Host %q = %d %q, want 403 unknown host", host, response.Status, response.Body)
		}
	}
}

func TestInvalidPathsAreRejected(t *testing.T) {
	server := startServer(t)
	seedPage(t, server, "apps", "todo", "<p>todo</p>")
	seedPage(t, server, "artifacts", "report", "<p>report</p>")
	seedPage(t, server, "apps", "career/tracker", "<p>tracker</p>")

	missing := []string{
		"/apps/missing", "/artifacts/missing", "/apps/report", "/artifacts/report/frame",
		"/apps/todo.sqlite", "/data/todo.sqlite", "/apps/todo.html", "/web/apps/todo.html",
		"/apps/Bad_Name", "/apps/data/todo", "/apps/apps/todo", "/apps/frame",
		"/apps/career/frame", "/apps/career/data/tracker.sqlite",
		"/apps/%2e%2e/data/todo.sqlite", "/apps/todo%2fframe", "/unknown",
	}
	for _, path := range missing {
		response := server.Get(t, path)
		if response.Status != 404 {
			t.Errorf("GET %s = %d, want 404", path, response.Status)
		}
		if csp := response.Header.Get("Content-Security-Policy"); csp != "" {
			t.Errorf("GET %s CSP = %q, want none", path, csp)
		}
	}
	for _, method := range []string{"POST", "DELETE", "PUT"} {
		for path, want := range map[string]int{
			"/": 405, "/apps/todo": 405, "/artifacts/report": 405,
		} {
			if status := server.Request(t, method, path, []byte("{}"), nil).Status; status != want {
				t.Errorf("%s %s = %d, want %d", method, path, status, want)
			}
		}
	}
}

func TestPagesCannotEscapeWebRoot(t *testing.T) {
	server := startServer(t)
	outside := filepath.Join(t.TempDir(), "secret.html")
	if err := os.WriteFile(outside, []byte("<p>secret</p>"), 0o666); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(server.Home, "web", "apps", "escape.html")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/apps/escape", "/apps/escape/frame"} {
		if status := server.Get(t, path).Status; status != 404 {
			t.Errorf("GET %s = %d, want 404", path, status)
		}
	}
	body := string(server.Get(t, "/").Body)
	if strings.Contains(body, "escape") {
		t.Errorf("library lists symlinked page outside web root")
	}
}

func assertHeaders(t *testing.T, response Response, csp string) {
	t.Helper()
	if got := response.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := response.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if got := response.Header.Get("Content-Security-Policy"); got != csp {
		t.Errorf("Content-Security-Policy = %q, want %q", got, csp)
	}
}

func sqlPost(t *testing.T, server *Server, app, body string, headers map[string]string) Response {
	t.Helper()
	if headers == nil {
		headers = map[string]string{
			"Origin":       server.BaseURL,
			"Content-Type": "application/json",
		}
	}
	return server.Request(t, http.MethodPost, "/api/apps/"+app+"/sql", []byte(body), headers)
}

func sqlRows(t *testing.T, response Response) []map[string]any {
	t.Helper()
	if response.Status != 200 {
		t.Fatalf("SQL request status = %d, body = %s", response.Status, response.Body)
	}
	decoder := json.NewDecoder(bytes.NewReader(response.Body))
	decoder.UseNumber()
	var result struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := decoder.Decode(&result); err != nil {
		t.Fatalf("decode SQL response %q: %v", response.Body, err)
	}
	if result.Rows == nil {
		t.Fatalf("SQL response rows is null: %s", response.Body)
	}
	return result.Rows
}

func TestSQLRouteAndOriginPolicy(t *testing.T) {
	server := launchServer(t, map[string]string{
		"TINYAPPS_HOME":  filepath.Join(t.TempDir(), "home"),
		"TINYAPPS_HOST":  "127.0.0.1",
		"TINYAPPS_PORT":  strconv.Itoa(freePort(t)),
		"TINYAPPS_HOSTS": "apps.example.com",
	})
	seedPage(t, server, "apps", "todo", "<p>todo</p>")
	seedPage(t, server, "apps", "career/tracker", "<p>tracker</p>")
	seedPage(t, server, "artifacts", "report", "<p>report</p>")
	port := strconv.Itoa(server.Port)

	for _, app := range []string{"todo", "career/tracker"} {
		rows := sqlRows(t, sqlPost(t, server, app, `{"sql":"SELECT 1 AS n"}`, nil))
		if len(rows) != 1 || rows[0]["n"] != json.Number("1") {
			t.Errorf("%s SELECT 1 rows = %#v", app, rows)
		}
	}

	for _, tt := range []struct {
		name   string
		host   string
		origin string
		want   int
	}{
		{"http proxy behind tls", "apps.example.com", "https://apps.example.com", 200},
		{"public host with port", "apps.example.com:" + port, "http://apps.example.com:" + port, 200},
		{"loopback http", "127.0.0.1:" + port, "http://127.0.0.1:" + port, 200},
		{"loopback https", "127.0.0.1:" + port, "https://127.0.0.1:" + port, 200},
		{"localhost case", "localhost:" + port, "https://LOCALHOST:" + port, 200},
		{"missing origin", "127.0.0.1:" + port, "", 403},
		{"null origin", "127.0.0.1:" + port, "null", 403},
		{"wrong host", "127.0.0.1:" + port, "https://evil.example", 403},
		{"wrong port", "127.0.0.1:" + port, "http://127.0.0.1:1", 403},
		{"missing port", "127.0.0.1:" + port, "http://127.0.0.1", 403},
		{"wrong scheme", "127.0.0.1:" + port, "ftp://127.0.0.1:" + port, 403},
		{"origin with path", "127.0.0.1:" + port, "http://127.0.0.1:" + port + "/other", 403},
		{"origin with trailing slash", "127.0.0.1:" + port, "http://127.0.0.1:" + port + "/", 403},
		{"origin with userinfo", "127.0.0.1:" + port, "http://user@127.0.0.1:" + port, 403},
		{"forwarded host does not override", "127.0.0.1:" + port, "https://evil.example", 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"sql":"SELECT 1 AS n"}`
			if tt.want == 403 {
				body = `{"sql":"CREATE TABLE blocked(x)"}`
			}
			headers := map[string]string{
				"Host":              tt.host,
				"Content-Type":      "application/json",
				"X-Forwarded-Host":  "evil.example",
				"X-Forwarded-Proto": "https",
			}
			if tt.origin != "" {
				headers["Origin"] = tt.origin
			}
			response := sqlPost(t, server, "todo", body, headers)
			if response.Status != tt.want {
				t.Fatalf("status = %d, want %d, body = %s", response.Status, tt.want, response.Body)
			}
			if tt.want == 403 && !bytes.Contains(response.Body, []byte(`"forbidden origin"`)) {
				t.Errorf("403 body = %s", response.Body)
			}
		})
	}

	rows := sqlRows(t, sqlPost(t, server, "todo", `{"sql":"SELECT count(*) AS n FROM sqlite_master WHERE name = 'blocked'"}`, nil))
	if rows[0]["n"] != json.Number("0") {
		t.Error("forbidden origin executed a write")
	}

	for _, path := range []string{
		"/api/apps/missing/sql", "/api/apps/Bad_Name/sql", "/api/apps/data/todo/sql",
		"/api/apps/report/sql", "/api/apps/todo/sql/other",
	} {
		response := server.Request(t, http.MethodPost, path, []byte(`{"sql":"SELECT 1"}`), map[string]string{
			"Origin": server.BaseURL, "Content-Type": "application/json",
		})
		if response.Status != 404 {
			t.Errorf("POST %s = %d, want 404", path, response.Status)
		}
	}
	if status := server.Request(t, http.MethodGet, "/api/apps/todo/sql", nil, map[string]string{"Origin": server.BaseURL}).Status; status != 405 {
		t.Errorf("GET SQL endpoint = %d, want 405", status)
	}
}

func TestSQLRequestValidationAndLimits(t *testing.T) {
	server := startServer(t)
	seedPage(t, server, "apps", "todo", "<p>todo</p>")

	for _, tt := range []struct {
		name    string
		headers map[string]string
		body    string
		want    int
		message string
	}{
		{"content type parameters", map[string]string{"Origin": server.BaseURL, "Content-Type": "application/json; charset=utf-8"}, `{"sql":"SELECT 1"}`, 200, ""},
		{"wrong content type", map[string]string{"Origin": server.BaseURL, "Content-Type": "text/plain"}, `{"sql":"SELECT 1"}`, 415, "expected application/json"},
		{"missing content type", map[string]string{"Origin": server.BaseURL}, `{"sql":"SELECT 1"}`, 415, "expected application/json"},
		{"malformed JSON", nil, `{"sql":`, 400, "bad request:"},
		{"empty body", nil, ``, 400, "bad request:"},
		{"trailing JSON", nil, `{"sql":"SELECT 1"} {"sql":"SELECT 2"}`, 400, "bad request:"},
		{"missing sql", nil, `{"params":[]}`, 400, "sql must be a string"},
		{"null sql", nil, `{"sql":null}`, 400, "sql must be a string"},
		{"numeric sql", nil, `{"sql":1}`, 400, "sql must be a string"},
		{"null params", nil, `{"sql":"SELECT 1","params":null}`, 400, "params must be a list or object"},
		{"string params", nil, `{"sql":"SELECT 1","params":"x"}`, 400, "params must be a list or object"},
		{"nested list param", nil, `{"sql":"SELECT 1","params":[[1]]}`, 400, "scalar values"},
		{"nested object param", nil, `{"sql":"SELECT 1","params":{"x":{"y":1}}}`, 400, "scalar values"},
		{"integer overflow", nil, `{"sql":"SELECT ?","params":[999999999999999999999999]}`, 400, "out of range"},
		{"float overflow", nil, `{"sql":"SELECT ?","params":[1e400]}`, 400, "out of range"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			response := sqlPost(t, server, "todo", tt.body, tt.headers)
			if response.Status != tt.want {
				t.Fatalf("status = %d, want %d, body = %s", response.Status, tt.want, response.Body)
			}
			if tt.message != "" && !bytes.Contains(response.Body, []byte(tt.message)) {
				t.Errorf("body = %s, want %q", response.Body, tt.message)
			}
		})
	}

	oversized := `{"sql":"SELECT 1","pad":"` + strings.Repeat("x", 1_000_000) + `"}`
	if response := sqlPost(t, server, "todo", oversized, nil); response.Status != 413 {
		t.Errorf("declared oversized body = %d %s, want 413", response.Status, response.Body)
	}
	// Give the request an unknown body length so it is sent chunked.
	request, err := http.NewRequest(http.MethodPost, server.BaseURL+"/api/apps/todo/sql", io.NopCloser(struct{ io.Reader }{bytes.NewReader([]byte(oversized))}))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", server.BaseURL)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 413 || !bytes.Contains(body, []byte("request too large")) {
		t.Errorf("chunked oversized body = %d %s, want 413", response.StatusCode, body)
	}

	multi := sqlPost(t, server, "todo", `{"sql":"CREATE TABLE should_not_exist(x); INSERT INTO should_not_exist VALUES(1)"}`, nil)
	if multi.Status != 400 || !bytes.Contains(multi.Body, []byte("You can only execute one statement at a time.")) {
		t.Fatalf("multiple statements = %d %s", multi.Status, multi.Body)
	}
	rows := sqlRows(t, sqlPost(t, server, "todo", `{"sql":"SELECT count(*) AS n FROM sqlite_master WHERE name = 'should_not_exist'"}`, nil))
	if rows[0]["n"] != json.Number("0") {
		t.Error("multiple statement request created a table")
	}
	nul := sqlPost(t, server, "todo", `{"sql":"SELECT 1\u0000; SELECT 2"}`, nil)
	if nul.Status != 400 || !bytes.Contains(nul.Body, []byte("null character")) {
		t.Errorf("NUL query = %d %s", nul.Status, nul.Body)
	}
	syntax := sqlPost(t, server, "todo", `{"sql":"SELECT FROM"}`, nil)
	if syntax.Status != 400 || bytes.Contains(syntax.Body, []byte(`"rows"`)) {
		t.Errorf("syntax error = %d %s", syntax.Status, syntax.Body)
	}
	for _, statement := range []string{
		"ATTACH DATABASE ':memory:' AS other", "DETACH DATABASE main",
	} {
		response := sqlPost(t, server, "todo", `{"sql":`+strconv.Quote(statement)+`}`, nil)
		if response.Status != 400 || !bytes.Contains(response.Body, []byte("not authorized")) {
			t.Errorf("%s = %d %s, want 400 not authorized", statement, response.Status, response.Body)
		}
	}
}

func TestSQLParamsResultsAndPersistence(t *testing.T) {
	server := startServer(t)
	seedPage(t, server, "apps", "todo", "<p>todo</p>")
	seedPage(t, server, "apps", "career/tracker", "<p>tracker</p>")

	rows := sqlRows(t, sqlPost(t, server, "todo", `{"sql":"PRAGMA journal_mode"}`, nil))
	if len(rows) != 1 || rows[0]["journal_mode"] != "wal" {
		t.Errorf("journal_mode = %#v, want wal", rows)
	}
	sqlRows(t, sqlPost(t, server, "todo", `{"sql":"CREATE TABLE items(id INTEGER PRIMARY KEY, label TEXT, amount REAL, data BLOB, optional TEXT)"}`, nil))

	rows = sqlRows(t, sqlPost(t, server, "todo",
		`{"sql":"INSERT INTO items VALUES (?, ?, ?, x'00FF', ?) RETURNING id, label, amount, data, optional","params":[9007199254740993,"alpha",1.25,null]}`, nil))
	if len(rows) != 1 || rows[0]["id"] != json.Number("9007199254740993") || rows[0]["label"] != "alpha" ||
		rows[0]["amount"] != json.Number("1.25") || rows[0]["data"] != "00ff" || rows[0]["optional"] != nil {
		t.Errorf("positional RETURNING row = %#v", rows)
	}
	rows = sqlRows(t, sqlPost(t, server, "todo",
		`{"sql":"INSERT INTO items (id, label, amount, data, optional) VALUES (:id, :label, :amount, NULL, :optional) RETURNING id, label","params":{"id":2,"label":"beta","amount":-0.5,"optional":"yes"}}`, nil))
	if len(rows) != 1 || rows[0]["id"] != json.Number("2") || rows[0]["label"] != "beta" {
		t.Errorf("named RETURNING row = %#v", rows)
	}

	rows = sqlRows(t, sqlPost(t, server, "todo",
		`{"sql":"SELECT id, label, amount, data, optional FROM items ORDER BY id"}`, nil))
	if len(rows) != 2 {
		t.Fatalf("select rows = %#v, want 2", rows)
	}
	if rows[0]["id"] != json.Number("2") || rows[0]["label"] != "beta" ||
		rows[0]["amount"] != json.Number("-0.5") || rows[0]["data"] != nil || rows[0]["optional"] != "yes" {
		t.Errorf("first row = %#v", rows[0])
	}
	if rows[1]["id"] != json.Number("9007199254740993") || rows[1]["amount"] != json.Number("1.25") ||
		rows[1]["data"] != "00ff" || rows[1]["optional"] != nil {
		t.Errorf("second row = %#v", rows[1])
	}
	if rows := sqlRows(t, sqlPost(t, server, "todo", `{"sql":"SELECT $value AS v","params":{"value":"dollar"}}`, nil)); len(rows) != 1 || rows[0]["v"] != "dollar" {
		t.Errorf("dollar named param row = %#v", rows)
	}
	if rows := sqlRows(t, sqlPost(t, server, "todo", `{"sql":"SELECT id FROM items WHERE id = -1"}`, nil)); len(rows) != 0 {
		t.Errorf("empty select rows = %#v", rows)
	}
	if rows := sqlRows(t, sqlPost(t, server, "todo", `{"sql":"UPDATE items SET label = ? WHERE id = ?","params":["updated",2]}`, nil)); len(rows) != 0 {
		t.Errorf("write without RETURNING rows = %#v", rows)
	}
	if rows := sqlRows(t, sqlPost(t, server, "todo", `{"sql":"SELECT label FROM items WHERE id = ?","params":[2]}`, nil)); len(rows) != 1 || rows[0]["label"] != "updated" {
		t.Errorf("updated row = %#v", rows)
	}

	database, err := sql.Open("sqlite", filepath.Join(server.Home, "data", "todo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	var count int
	if err := database.QueryRow("SELECT count(*) FROM items").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("persisted row count = %d, want 2", count)
	}
	var mode string
	if err := database.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Errorf("persisted journal_mode = %q, want wal", mode)
	}

	sqlRows(t, sqlPost(t, server, "career/tracker", `{"sql":"CREATE TABLE notes(body TEXT)"}`, nil))
	response := sqlPost(t, server, "career/tracker", `{"sql":"INSERT INTO notes VALUES (?) RETURNING body","params":["nested"]}`, nil)
	if rows := sqlRows(t, response); len(rows) != 1 || rows[0]["body"] != "nested" {
		t.Errorf("nested app row = %#v", rows)
	}
	nested, err := sql.Open("sqlite", filepath.Join(server.Home, "web", "career", "data", "tracker.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer nested.Close()
	var body string
	if err := nested.QueryRow("SELECT body FROM notes").Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != "nested" {
		t.Errorf("nested persisted body = %q, want nested", body)
	}
}

func TestBlobLifecycleAndRanges(t *testing.T) {
	server := startServer(t)
	seedPage(t, server, "apps", "todo", "<p>todo</p>")
	seedPage(t, server, "apps", "career/tracker", "<p>tracker</p>")
	digest := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	upload := func(app string, data []byte, contentType string, chunked bool) Response {
		headers := map[string]string{"Origin": server.BaseURL}
		if contentType != "" {
			headers["Content-Type"] = contentType
		}
		path := "/api/apps/" + app + "/blobs"
		if !chunked {
			return server.Request(t, http.MethodPost, path, data, headers)
		}
		request, err := http.NewRequest(http.MethodPost, server.BaseURL+path, io.NopCloser(struct{ io.Reader }{bytes.NewReader(data)}))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Origin", server.BaseURL)
		request.Header.Set("Content-Type", contentType)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return Response{Status: response.StatusCode, Header: response.Header, Body: body}
	}
	hashFrom := func(t *testing.T, response Response) string {
		t.Helper()
		if response.Status != http.StatusOK {
			t.Fatalf("upload status = %d, body = %s", response.Status, response.Body)
		}
		var payload struct {
			Hash string `json:"hash"`
		}
		if err := json.Unmarshal(response.Body, &payload); err != nil {
			t.Fatalf("decode upload response %q: %v", response.Body, err)
		}
		return payload.Hash
	}
	expectMissing := func(t *testing.T, path string) {
		t.Helper()
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s should be removed, stat error = %v", path, err)
		}
	}

	for _, tt := range []struct {
		app string
		dir string
	}{
		{"todo", filepath.Join(server.Home, "data", "todo", "blobs")},
		{"career/tracker", filepath.Join(server.Home, "web", "career", "data", "tracker", "blobs")},
	} {
		t.Run(tt.app, func(t *testing.T) {
			if err := os.MkdirAll(tt.dir, 0o777); err != nil {
				t.Fatal(err)
			}
			existing := []byte("existing bytes")
			existingHash := digest(existing)
			if err := os.WriteFile(filepath.Join(tt.dir, existingHash), existing, 0o666); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tt.dir, existingHash+".type"), []byte("audio/mpeg"), 0o666); err != nil {
				t.Fatal(err)
			}
			response := server.Get(t, "/apps/"+tt.app+"/blobs/"+existingHash)
			if response.Status != http.StatusOK || !bytes.Equal(response.Body, existing) {
				t.Fatalf("seeded blob GET = %d %q", response.Status, response.Body)
			}
			if got := response.Header.Get("Content-Type"); got != "audio/mpeg" {
				t.Errorf("seeded Content-Type = %q, want audio/mpeg", got)
			}
			if got := response.Header.Get("Accept-Ranges"); got != "bytes" {
				t.Errorf("Accept-Ranges = %q, want bytes", got)
			}
			if got := response.Header.Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			if got := response.Header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if got := response.Header.Get("Content-Security-Policy"); got != "sandbox" {
				t.Errorf("Content-Security-Policy = %q, want sandbox", got)
			}

			payload := bytes.Repeat([]byte{0, 1, 2, 255, 'a'}, 260_000)
			hash := digest(payload)
			uploaded := hashFrom(t, upload(tt.app, payload, "image/png", tt.app == "career/tracker"))
			if uploaded != hash {
				t.Fatalf("upload hash = %q, want %q", uploaded, hash)
			}
			stored, err := os.ReadFile(filepath.Join(tt.dir, hash))
			if err != nil || !bytes.Equal(stored, payload) {
				t.Errorf("stored blob bytes mismatch, err = %v", err)
			}
			storedType, err := os.ReadFile(filepath.Join(tt.dir, hash+".type"))
			if err != nil || string(storedType) != "image/png" {
				t.Errorf("stored type = %q, err = %v, want image/png", storedType, err)
			}
			entries, err := os.ReadDir(tt.dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), ".upload-") {
					t.Errorf("staging file left behind: %s", entry.Name())
				}
			}

			blobURL := "/apps/" + tt.app + "/blobs/" + hash
			response = server.Get(t, blobURL)
			if response.Status != http.StatusOK || !bytes.Equal(response.Body, payload) {
				t.Fatalf("full GET = %d, body length %d", response.Status, len(response.Body))
			}
			if got := response.Header.Get("Content-Type"); got != "image/png" {
				t.Errorf("GET Content-Type = %q, want image/png", got)
			}
			if got := response.Header.Get("Content-Length"); got != strconv.Itoa(len(payload)) {
				t.Errorf("GET Content-Length = %q, want %d", got, len(payload))
			}

			response = server.Request(t, http.MethodHead, blobURL, nil, nil)
			if response.Status != http.StatusOK || len(response.Body) != 0 || response.Header.Get("Content-Length") != strconv.Itoa(len(payload)) {
				t.Errorf("HEAD = %d, body %d, Content-Length %q", response.Status, len(response.Body), response.Header.Get("Content-Length"))
			}

			total := strconv.Itoa(len(payload))
			for _, rangeCase := range []struct {
				name         string
				header       string
				wantStatus   int
				wantBody     []byte
				contentRange string
			}{
				{"bounded", "bytes=1-3", 206, payload[1:4], "bytes 1-3/" + total},
				{"open-ended", "bytes=" + strconv.Itoa(len(payload)-4) + "-", 206, payload[len(payload)-4:], "bytes " + strconv.Itoa(len(payload)-4) + "-" + strconv.Itoa(len(payload)-1) + "/" + total},
				{"suffix", "bytes=-4", 206, payload[len(payload)-4:], "bytes " + strconv.Itoa(len(payload)-4) + "-" + strconv.Itoa(len(payload)-1) + "/" + total},
				{"unsatisfiable", "bytes=" + total + "-", 416, nil, "bytes */" + total},
			} {
				t.Run(rangeCase.name, func(t *testing.T) {
					response := server.Request(t, http.MethodGet, blobURL, nil, map[string]string{"Range": rangeCase.header})
					if response.Status != rangeCase.wantStatus {
						t.Fatalf("Range %q status = %d, want %d", rangeCase.header, response.Status, rangeCase.wantStatus)
					}
					if rangeCase.wantBody != nil && !bytes.Equal(response.Body, rangeCase.wantBody) {
						t.Errorf("Range %q body = %q, want %q", rangeCase.header, response.Body, rangeCase.wantBody)
					}
					if got := response.Header.Get("Content-Range"); got != rangeCase.contentRange {
						t.Errorf("Range %q Content-Range = %q, want %q", rangeCase.header, got, rangeCase.contentRange)
					}
					if rangeCase.wantStatus == 206 && response.Header.Get("Accept-Ranges") != "bytes" {
						t.Errorf("Range %q Accept-Ranges = %q", rangeCase.header, response.Header.Get("Accept-Ranges"))
					}
				})
			}

			if tt.app == "todo" {
				if got := hashFrom(t, upload(tt.app, payload, "video/mp4", false)); got != hash {
					t.Errorf("reupload hash = %q, want %q", got, hash)
				}
				if got := server.Get(t, blobURL).Header.Get("Content-Type"); got != "video/mp4" {
					t.Errorf("reupload Content-Type = %q, want video/mp4", got)
				}
			}

			emptyHash := hashFrom(t, upload(tt.app, []byte{}, "", false))
			if emptyHash != digest(nil) {
				t.Errorf("empty hash = %q, want %q", emptyHash, digest(nil))
			}
			response = server.Get(t, "/apps/"+tt.app+"/blobs/"+emptyHash)
			if response.Status != http.StatusOK || len(response.Body) != 0 || response.Header.Get("Content-Length") != "0" || response.Header.Get("Content-Type") != "application/octet-stream" {
				t.Errorf("empty blob GET = %d, len %d, Content-Length %q, type %q", response.Status, len(response.Body), response.Header.Get("Content-Length"), response.Header.Get("Content-Type"))
			}

			if tt.app == "todo" {
				fallback := []byte("invalid content type")
				fallbackHash := hashFrom(t, upload(tt.app, fallback, "not a valid type", false))
				if got := server.Get(t, "/apps/"+tt.app+"/blobs/"+fallbackHash).Header.Get("Content-Type"); got != "application/octet-stream" {
					t.Errorf("invalid stored type served as %q, want application/octet-stream", got)
				}
			}

			noType := []byte("sidecar missing")
			noTypeHash := digest(noType)
			if err := os.WriteFile(filepath.Join(tt.dir, noTypeHash), noType, 0o666); err != nil {
				t.Fatal(err)
			}
			if got := server.Get(t, "/apps/"+tt.app+"/blobs/"+noTypeHash).Header.Get("Content-Type"); got != "application/octet-stream" {
				t.Errorf("blob without sidecar Content-Type = %q, want application/octet-stream", got)
			}

			deleteHeaders := map[string]string{"Origin": server.BaseURL}
			for _, deleteHash := range []string{existingHash, noTypeHash, hash} {
				response = server.Request(t, http.MethodDelete, "/api/apps/"+tt.app+"/blobs/"+deleteHash, nil, deleteHeaders)
				if response.Status != http.StatusOK {
					t.Fatalf("DELETE %s status = %d, body = %s", deleteHash, response.Status, response.Body)
				}
				expectMissing(t, filepath.Join(tt.dir, deleteHash))
				expectMissing(t, filepath.Join(tt.dir, deleteHash+".type"))
				if status := server.Get(t, "/apps/"+tt.app+"/blobs/"+deleteHash).Status; status != http.StatusNotFound {
					t.Errorf("GET deleted %s = %d, want 404", deleteHash, status)
				}
				again := server.Request(t, http.MethodDelete, "/api/apps/"+tt.app+"/blobs/"+deleteHash, nil, deleteHeaders)
				if again.Status != http.StatusNotFound {
					t.Errorf("second DELETE %s = %d, want 404", deleteHash, again.Status)
				}
			}
		})
	}
}

func TestBlobRoutesAndOriginPolicy(t *testing.T) {
	server := launchServer(t, map[string]string{
		"TINYAPPS_HOME":  filepath.Join(t.TempDir(), "home"),
		"TINYAPPS_HOST":  "127.0.0.1",
		"TINYAPPS_PORT":  strconv.Itoa(freePort(t)),
		"TINYAPPS_HOSTS": "apps.example.com",
	})
	seedPage(t, server, "apps", "todo", "<p>todo</p>")
	seedPage(t, server, "apps", "career/tracker", "<p>tracker</p>")
	seedPage(t, server, "artifacts", "report", "<p>report</p>")
	port := strconv.Itoa(server.Port)
	hashOf := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}

	for _, tt := range []struct {
		name   string
		host   string
		origin string
		want   int
	}{
		{"loopback", "127.0.0.1:" + port, "http://127.0.0.1:" + port, 200},
		{"proxy behind tls", "apps.example.com", "https://apps.example.com", 200},
		{"missing origin", "127.0.0.1:" + port, "", 403},
		{"null origin", "127.0.0.1:" + port, "null", 403},
		{"foreign origin", "127.0.0.1:" + port, "https://evil.example", 403},
		{"wrong port", "127.0.0.1:" + port, "http://127.0.0.1:1", 403},
		{"forwarded host does not override", "127.0.0.1:" + port, "https://evil.example", 403},
	} {
		t.Run("upload "+tt.name, func(t *testing.T) {
			data := []byte("upload " + tt.name)
			hash := hashOf(data)
			headers := map[string]string{
				"Host":              tt.host,
				"Content-Type":      "text/plain",
				"X-Forwarded-Host":  "evil.example",
				"X-Forwarded-Proto": "https",
			}
			if tt.origin != "" {
				headers["Origin"] = tt.origin
			}
			response := server.Request(t, http.MethodPost, "/api/apps/todo/blobs", data, headers)
			if response.Status != tt.want {
				t.Fatalf("status = %d, want %d, body = %s", response.Status, tt.want, response.Body)
			}
			if tt.want == 403 && !bytes.Contains(response.Body, []byte(`"forbidden origin"`)) {
				t.Errorf("403 body = %s", response.Body)
			}
			if tt.want == 200 && !bytes.Contains(response.Body, []byte(`"hash":"`+hash+`"`)) {
				t.Errorf("200 body = %s, want hash %s", response.Body, hash)
			}
			wantGet := http.StatusNotFound
			if tt.want == http.StatusOK {
				wantGet = http.StatusOK
			}
			if got := server.Get(t, "/apps/todo/blobs/"+hash).Status; got != wantGet {
				t.Errorf("GET uploaded blob = %d, want %d", got, wantGet)
			}
		})
	}

	protected := []byte("protected")
	protectedHash := hashOf(protected)
	validOrigin := map[string]string{"Origin": server.BaseURL, "Content-Type": "image/png"}
	uploadResponse := server.Request(t, http.MethodPost, "/api/apps/todo/blobs", protected, validOrigin)
	if uploadResponse.Status != http.StatusOK {
		t.Fatalf("seed upload = %d %s", uploadResponse.Status, uploadResponse.Body)
	}
	protectedURL := "/api/apps/todo/blobs/" + protectedHash

	for _, tt := range []struct {
		name   string
		host   string
		origin string
	}{
		{"missing origin", "127.0.0.1:" + port, ""},
		{"null origin", "127.0.0.1:" + port, "null"},
		{"foreign host", "127.0.0.1:" + port, "https://evil.example"},
		{"wrong port", "127.0.0.1:" + port, "http://127.0.0.1:1"},
		{"forwarded host does not override", "127.0.0.1:" + port, "https://evil.example"},
	} {
		t.Run("delete "+tt.name, func(t *testing.T) {
			headers := map[string]string{"Host": tt.host, "X-Forwarded-Host": "evil.example"}
			if tt.origin != "" {
				headers["Origin"] = tt.origin
			}
			response := server.Request(t, http.MethodDelete, protectedURL, nil, headers)
			if response.Status != http.StatusForbidden || !bytes.Contains(response.Body, []byte(`"forbidden origin"`)) {
				t.Fatalf("DELETE = %d %s, want 403 forbidden origin", response.Status, response.Body)
			}
			if status := server.Get(t, "/apps/todo/blobs/"+protectedHash).Status; status != http.StatusOK {
				t.Errorf("rejected delete removed blob, GET = %d", status)
			}
		})
	}

	proxyOrigin := map[string]string{"Host": "apps.example.com", "Origin": "https://apps.example.com"}
	response := server.Request(t, http.MethodDelete, protectedURL, nil, proxyOrigin)
	if response.Status != http.StatusOK || !bytes.Contains(response.Body, []byte(`"hash":"`+protectedHash+`"`)) {
		t.Fatalf("proxy DELETE = %d %s", response.Status, response.Body)
	}
	if status := server.Get(t, "/apps/todo/blobs/"+protectedHash).Status; status != http.StatusNotFound {
		t.Errorf("GET after delete = %d, want 404", status)
	}
	if status := server.Request(t, http.MethodDelete, protectedURL, nil, map[string]string{"Origin": server.BaseURL}).Status; status != http.StatusNotFound {
		t.Errorf("DELETE missing blob = %d, want 404", status)
	}
	if status := server.Request(t, http.MethodDelete, "/api/apps/todo/blobs/"+strings.Repeat("0", 64), nil, map[string]string{"Origin": server.BaseURL}).Status; status != http.StatusNotFound {
		t.Errorf("DELETE other missing blob = %d, want 404", status)
	}

	for _, path := range []string{
		"/api/apps/missing/blobs", "/api/apps/report/blobs", "/api/apps/Bad_Name/blobs",
	} {
		if status := server.Request(t, http.MethodPost, path, []byte("data"), map[string]string{"Origin": server.BaseURL}).Status; status != http.StatusNotFound {
			t.Errorf("POST %s = %d, want 404", path, status)
		}
	}
	for _, path := range []string{
		"/api/apps/todo/blobs/not-a-hash", "/api/apps/todo/blobs/" + strings.ToUpper(protectedHash),
	} {
		for _, method := range []string{http.MethodPost, http.MethodDelete} {
			if status := server.Request(t, method, path, []byte("data"), map[string]string{"Origin": server.BaseURL}).Status; status != http.StatusNotFound {
				t.Errorf("%s %s = %d, want 404", method, path, status)
			}
		}
	}
	for _, path := range []string{
		"/apps/missing/blobs/" + protectedHash, "/apps/report/blobs/" + protectedHash,
		"/apps/todo/blobs/not-a-hash", "/apps/todo/blobs/" + strings.ToUpper(protectedHash), "/apps/todo/blobs",
	} {
		if status := server.Get(t, path).Status; status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, status)
		}
	}

	for _, tt := range []struct {
		name   string
		method string
		path   string
		allow  string
	}{
		{"GET upload route", http.MethodGet, "/api/apps/todo/blobs", http.MethodPost},
		{"DELETE upload route", http.MethodDelete, "/api/apps/todo/blobs", http.MethodPost},
		{"POST delete route", http.MethodPost, "/api/apps/todo/blobs/" + protectedHash, http.MethodDelete},
		{"GET delete route", http.MethodGet, "/api/apps/todo/blobs/" + protectedHash, http.MethodDelete},
	} {
		t.Run(tt.name, func(t *testing.T) {
			response := server.Request(t, tt.method, tt.path, nil, map[string]string{"Origin": server.BaseURL})
			if response.Status != http.StatusMethodNotAllowed || response.Header.Get("Allow") != tt.allow {
				t.Errorf("%s %s = %d Allow %q, want 405 Allow %q", tt.method, tt.path, response.Status, response.Header.Get("Allow"), tt.allow)
			}
		})
	}
}

func TestBrowserSDK(t *testing.T) {
	if os.Getenv("TINYAPPS_TEST_BROWSER") != "1" {
		t.Skip("run make test-browser-go to run the browser check")
	}
	for name, prefix := range map[string]string{"root": "", "prefix": "/tinyapps"} {
		t.Run(name, func(t *testing.T) {
			server := launchServer(t, map[string]string{
				"TINYAPPS_HOME":      filepath.Join(t.TempDir(), "home"),
				"TINYAPPS_HOST":      "127.0.0.1",
				"TINYAPPS_PORT":      strconv.Itoa(freePort(t)),
				"TINYAPPS_BASE_PATH": prefix,
			})
			seedPage(t, server, "apps", "sqlapp", `<!doctype html>
<meta charset="utf-8">
<script>
const report = output => parent.postMessage({ sdkTestOutput: output }, "*");
(async () => {
  try {
    await app.sql("CREATE TABLE notes(body TEXT)");
    await app.sql("INSERT INTO notes VALUES (?)", ["hello from browser"]);
    const rows = await app.sql("SELECT body, ? AS echo FROM notes ORDER BY rowid DESC LIMIT 1", [42]);
    let invalidDelete = "";
    try {
      await app.deleteBlob("not-a-hash");
    } catch (err) {
      invalidDelete = err.message;
    }
    const png = Uint8Array.from(atob("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="), c => c.charCodeAt(0));
    const hash = await app.putBlob(new Blob([png], { type: "image/png" }));
    const img = new Image();
    await new Promise((resolve, reject) => {
      img.onload = resolve;
      img.onerror = () => reject(new Error("blob image failed"));
      img.src = "blobs/" + hash;
      document.body.append(img);
    });
    const deleted = await app.deleteBlob(hash);
    report(JSON.stringify({ rows, hash, width: img.naturalWidth, deleted, invalidDelete }));
  } catch (err) {
    report("error: " + err.message);
  }
})();
</script>`)

			ctx, cancel := chromedp.NewContext(t.Context(), chromedp.WithErrorf(t.Logf))
			defer cancel()
			ctx, timeout := context.WithTimeout(ctx, 20*time.Second)
			defer timeout()

			// Install the test listener before navigation. The sandboxed iframe has
			// an opaque origin, so the fixture reports its result via postMessage.
			if _, err := chromedp.Call(ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
				Source: `if (window === window.top) {
  addEventListener("message", (event) => {
    if (event.source === document.querySelector("iframe")?.contentWindow &&
        typeof event.data?.sdkTestOutput === "string") {
      window.sdkTestOutput = event.data.sdkTestOutput;
    }
  });
}`,
			}); err != nil {
				t.Fatalf("install browser test listener: %v", err)
			}
			if _, err := chromedp.Run(ctx, chromedp.Navigate(server.BaseURL+prefix+"/apps/sqlapp")); err != nil {
				t.Fatalf("open app in Chrome: %v", err)
			}
			output, err := chromedp.Run(ctx, chromedp.Poll[string]("window.sdkTestOutput", chromedp.WithPollingTimeout(5*time.Second)))
			if err != nil {
				t.Fatalf("wait for app output: %v", err)
			}
			type note struct {
				Body string `json:"body"`
				Echo int    `json:"echo"`
			}
			var result struct {
				Rows          []note `json:"rows"`
				Hash          string `json:"hash"`
				Width         int    `json:"width"`
				Deleted       string `json:"deleted"`
				InvalidDelete string `json:"invalidDelete"`
			}
			if err := json.Unmarshal([]byte(output), &result); err != nil {
				t.Fatalf("invalid app output %q: %v", output, err)
			}
			want := note{Body: "hello from browser", Echo: 42}
			if len(result.Rows) != 1 || result.Rows[0] != want {
				t.Errorf("SQL rows = %+v, want [%+v]", result.Rows, want)
			}
			hash, err := hex.DecodeString(result.Hash)
			if err != nil || len(hash) != sha256.Size || hex.EncodeToString(hash) != result.Hash {
				t.Fatalf("invalid blob hash %q", result.Hash)
			}
			if result.Deleted != result.Hash || result.InvalidDelete != "invalid blob hash" {
				t.Errorf("deleteBlob returned %q, invalid delete error %q", result.Deleted, result.InvalidDelete)
			}
			if result.Width != 1 {
				t.Errorf("blob image width = %d, want 1", result.Width)
			}
			if status := server.Get(t, prefix+"/apps/sqlapp/blobs/"+result.Hash).Status; status != http.StatusNotFound {
				t.Errorf("deleted blob status = %d, want 404", status)
			}

			database, err := sql.Open("sqlite", filepath.Join(server.Home, "data", "sqlapp.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			var body string
			if err := database.QueryRow("SELECT body FROM notes").Scan(&body); err != nil {
				t.Fatal(err)
			}
			if body != "hello from browser" {
				t.Errorf("browser write persisted body = %q", body)
			}
		})
	}
}
