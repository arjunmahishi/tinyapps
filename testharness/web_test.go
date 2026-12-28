package testharness

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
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
