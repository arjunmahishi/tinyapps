package testharness

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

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
	seedPage(t, server, "apps", "ignore-me/frame", "<p>frame</p>")
	seedPage(t, server, "artifacts", "data/secret", "<p>secret</p>")

	for _, route := range []string{"/", "/apps", "/artifacts"} {
		response := server.Get(t, route)
		if response.Status != 200 {
			t.Fatalf("GET %s = %d", route, response.Status)
		}
		body := string(response.Body)
		for _, expected := range []string{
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
	server := startServer(t)
	seedPage(t, server, "apps", "todo", "<p>todo</p>")
	seedPage(t, server, "apps", "career/tracker", "<p>tracker</p>")

	host := server.Get(t, "/apps/career/tracker")
	if host.Status != 200 {
		t.Fatalf("host status = %d", host.Status)
	}
	assertHeaders(t, host, "frame-ancestors 'none'")
	body := string(host.Body)
	for _, expected := range []string{
		`<iframe sandbox="allow-scripts allow-downloads" allow="clipboard-write" src="/apps/career/tracker/frame"></iframe>`,
		`const api = "/api/apps/career/tracker";`,
		`<title>career/tracker</title>`,
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("host page missing %q", expected)
		}
	}

	frame := server.Get(t, "/apps/todo/frame")
	if frame.Status != 200 {
		t.Fatalf("frame status = %d", frame.Status)
	}
	assertHeaders(t, frame, "sandbox allow-scripts allow-downloads; connect-src 'none'; form-action 'none'")
	body = string(frame.Body)
	for _, expected := range []string{`name: "todo"`, `<p>todo</p>`, `window.app`} {
		if !strings.Contains(body, expected) {
			t.Errorf("frame missing %q", expected)
		}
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
			"/": 405, "/apps/todo": 405, "/artifacts/report": 405, "/api/apps/todo/blobs": 404,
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
		"/api/apps/report/sql", "/api/apps/todo/blobs", "/api/apps/todo/sql/other",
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

func TestBrowserSQL(t *testing.T) {
	python := os.Getenv("TINYAPPS_BROWSER_PYTHON")
	if python == "" {
		t.Skip("set TINYAPPS_BROWSER_PYTHON (or run make test-browser-go) to run the browser check")
	}
	server := startServer(t)
	seedPage(t, server, "apps", "sqlapp", `<!doctype html>
<meta charset="utf-8">
<output id="out">pending</output>
<script>
const out = document.querySelector("#out");
(async () => {
  try {
    await app.sql("CREATE TABLE notes(body TEXT)");
    await app.sql("INSERT INTO notes VALUES (?)", ["hello from browser"]);
    const rows = await app.sql("SELECT body, ? AS echo FROM notes ORDER BY rowid DESC LIMIT 1", [42]);
    out.textContent = JSON.stringify(rows);
  } catch (err) {
    out.textContent = "error: " + err.message;
  }
})();
</script>`)

	const script = `
import json
import sys
from playwright.sync_api import expect, sync_playwright

with sync_playwright() as p, p.chromium.launch(channel="chrome") as browser:
    page = browser.new_page()
    log = []
    page.on("console", lambda m: log.append(f"console {m.type}: {m.text}"))
    page.on("pageerror", lambda e: log.append(f"page error: {e}"))
    page.on("requestfailed", lambda r: log.append(f"request failed: {r.url} {r.failure}"))
    page.goto(sys.argv[1] + "/apps/sqlapp")
    frame = page.frame_locator("iframe")
    out = frame.locator("#out")
    try:
        expect(out).not_to_have_text("pending", timeout=5000)
    except AssertionError:
        raise AssertionError(f"app output: {out.text_content()!r}\n" + "\n".join(log))
    text = out.text_content()
    try:
        result = json.loads(text)
    except ValueError:
        raise AssertionError(f"app output: {text!r}\n" + "\n".join(log))
    expected = [{"body": "hello from browser", "echo": 42}]
    if result != expected:
        raise AssertionError(f"SQL result = {result!r}, want {expected!r}\n" + "\n".join(log))
`
	command := exec.Command(python, "-c", script, server.BaseURL)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("browser check failed: %v\n%s", err, output)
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
}
