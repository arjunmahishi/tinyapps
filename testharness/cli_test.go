package testharness

import (
	"bytes"
	"debug/buildinfo"
	"fmt"
	"image"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStartupCreatesLayoutAndServes(t *testing.T) {
	server := startServer(t)
	assertLayout(t, server.Home)
	server.WaitForOutput(t, fmt.Sprintf("tinyapps serving %s on :%d", server.Home, server.Port))

	response := server.Get(t, "/")
	if response.Status >= 500 {
		t.Errorf("GET / returned %d", response.Status)
	}
}

func TestHomeDefaultsBelowUserHome(t *testing.T) {
	userHome := t.TempDir()
	port := freePort(t)
	server := launchServer(t, map[string]string{
		"HOME":          userHome,
		"TINYAPPS_HOST": "127.0.0.1",
		"TINYAPPS_PORT": strconv.Itoa(port),
	})
	home := filepath.Join(userHome, "tinyapps")
	assertLayout(t, home)
	server.WaitForOutput(t, fmt.Sprintf("tinyapps serving %s on :%d", home, port))
}

func TestDefaultHostBindsLoopback(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	server := launchServer(t, map[string]string{
		"TINYAPPS_HOME": home,
		"TINYAPPS_PORT": strconv.Itoa(freePort(t)),
	})
	assertLayout(t, server.Home)
	response := server.Get(t, "/")
	if response.Status >= 500 {
		t.Errorf("GET / returned %d", response.Status)
	}
}

func TestStartupPreservesExistingContent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	page := filepath.Join(home, "web", "apps", "todo.html")
	if err := os.MkdirAll(filepath.Dir(page), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(page, []byte("<p>todo</p>"), 0o666); err != nil {
		t.Fatal(err)
	}
	launchServer(t, map[string]string{
		"TINYAPPS_HOME": home,
		"TINYAPPS_HOST": "127.0.0.1",
		"TINYAPPS_PORT": strconv.Itoa(freePort(t)),
	})
	data, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "<p>todo</p>" {
		t.Errorf("existing page changed to %q", data)
	}
}

func TestInvalidConfigExitsWithError(t *testing.T) {
	for _, tt := range []struct{ name, key, value string }{
		{"port", "TINYAPPS_PORT", "not-a-port"},
		{"relative", "TINYAPPS_BASE_PATH", "tinyapps"},
		{"trailing slash", "TINYAPPS_BASE_PATH", "/tinyapps/"},
		{"double slash", "TINYAPPS_BASE_PATH", "//tinyapps"},
		{"dot segment", "TINYAPPS_BASE_PATH", "/apps/../tinyapps"},
		{"encoded slash", "TINYAPPS_BASE_PATH", "/tiny%2Fapps"},
		{"full URL", "TINYAPPS_BASE_PATH", "https://example.com/tinyapps"},
		{"query", "TINYAPPS_BASE_PATH", "/tinyapps?query"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := runProcess(t, 5*time.Second, map[string]string{
				"TINYAPPS_HOME": filepath.Join(t.TempDir(), "home"),
				tt.key:          tt.value,
			})
			assertFailed(t, result)
			if !strings.Contains(result.Stderr, tt.key) {
				t.Errorf("startup error does not mention %s: %q", tt.key, result.Stderr)
			}
		})
	}
}

func TestInvalidHomeExitsWithError(t *testing.T) {
	blockedHome := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blockedHome, []byte("file"), 0o666); err != nil {
		t.Fatal(err)
	}
	result := runProcess(t, 5*time.Second, map[string]string{
		"TINYAPPS_HOME": blockedHome,
		"TINYAPPS_HOST": "127.0.0.1",
		"TINYAPPS_PORT": strconv.Itoa(freePort(t)),
	})
	assertFailed(t, result)
}

func TestOccupiedPortExitsWithError(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	result := runProcess(t, 5*time.Second, map[string]string{
		"TINYAPPS_HOME": filepath.Join(t.TempDir(), "home"),
		"TINYAPPS_HOST": "127.0.0.1",
		"TINYAPPS_PORT": strconv.Itoa(port),
	})
	assertFailed(t, result)
}

func assertLayout(t *testing.T, home string) {
	t.Helper()
	for _, relative := range []string{"web/apps", "web/artifacts", "data"} {
		path := filepath.Join(home, relative)
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("missing directory %s: %v", path, err)
			continue
		}
		if !info.IsDir() {
			t.Errorf("%s is not a directory", path)
		}
	}
}

func assertFailed(t *testing.T, result ProcessResult) {
	t.Helper()
	if result.ExitCode == 0 {
		t.Errorf("process exited 0\nstdout: %s\nstderr: %s", result.Stdout, result.Stderr)
	}
	if result.Stderr == "" {
		t.Errorf("expected an error on stderr\nstdout: %s", result.Stdout)
	}
}

func TestCLIWithoutConfig(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	env := map[string]string{"TINYAPPS_HOME": home, "TINYAPPS_PORT": "not-a-port"}
	info, err := buildinfo.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	settings := make(map[string]string)
	for _, setting := range info.Settings {
		settings[setting.Key] = setting.Value
	}
	wantVersion := []string{"tinyapps dev\n"}
	if revision, timestamp := settings["vcs.revision"], settings["vcs.time"]; revision != "" && timestamp != "" {
		short := revision[:7]
		date, _, _ := strings.Cut(timestamp, "T")
		version := "dev"
		moduleVersion := strings.TrimSuffix(info.Main.Version, "+dirty")
		if strings.HasPrefix(moduleVersion, "v") && !strings.Contains(moduleVersion, revision[:12]) {
			version = moduleVersion
		}
		wantVersion = []string{fmt.Sprintf("tinyapps %s (%s, %s)\n", version, short, date)}
	}
	for _, tt := range []struct {
		name string
		args []string
		want []string
		fail bool
	}{
		{"root help", []string{"--help"}, []string{"Usage: tinyapps [command]", "skill", "delete", "list", "screenshot", "version"}, false},
		{"skill help", []string{"skill", "-h"}, []string{"Usage: tinyapps skill"}, false},
		{"delete help", []string{"delete", "--help"}, []string{"Usage: tinyapps delete <apps|artifacts> <name>"}, false},
		{"list help", []string{"list", "--help"}, []string{"Usage: tinyapps list [apps|artifacts]"}, false},
		{"screenshot help", []string{"screenshot", "--help"}, []string{"Usage: tinyapps screenshot <apps|artifacts> <name> [dir] [--size WxH[,WxH...]]", "defaults to 390x844, 768x1024, and 1440x900"}, false},
		{"screenshot missing page", []string{"screenshot", "apps", "todo"}, []string{"no such app: todo"}, true},
		{"screenshot invalid kind", []string{"screenshot", "pages", "todo"}, []string{"invalid kind: pages"}, true},
		{"screenshot invalid size", []string{"screenshot", "apps", "todo", "--size", "wide"}, []string{`invalid size "wide"`, "Usage: tinyapps screenshot"}, true},
		{"version help", []string{"version", "--help"}, []string{"Usage: tinyapps version"}, false},
		{"version", []string{"version"}, wantVersion, false},
		{"version rejects arguments", []string{"version", "extra"}, []string{"Usage: tinyapps version"}, true},
		{"unknown command", []string{"unknown"}, []string{`unknown command "unknown"`, "Usage: tinyapps [command]"}, true},
		{"invalid arguments", []string{"delete", "apps"}, []string{"Usage: tinyapps delete <apps|artifacts> <name>"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := runProcess(t, 5*time.Second, env, tt.args...)
			output := result.Stdout
			if tt.fail {
				assertFailed(t, result)
				if result.Stdout != "" {
					t.Errorf("unexpected stdout: %q", result.Stdout)
				}
				output = result.Stderr
			} else if result.ExitCode != 0 || result.Stderr != "" {
				t.Fatalf("command failed: %+v", result)
			}
			for _, want := range tt.want {
				if !strings.Contains(output, want) {
					t.Errorf("output %q missing %q", output, want)
				}
			}
		})
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("command created configured home %s (stat error: %v)", home, err)
	}
}

func TestSkillPrintsEmbeddedMarkdown(t *testing.T) {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate integration test directory")
	}
	expected, err := os.ReadFile(filepath.Join(filepath.Dir(currentFile), "..", "internal", "cli", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "home")
	result := runProcess(t, 5*time.Second, map[string]string{
		"TINYAPPS_HOME": home,
		"TINYAPPS_PORT": "not-a-port",
	}, "skill")
	if result.ExitCode != 0 {
		t.Fatalf("skill exited %d\nstdout: %s\nstderr: %s", result.ExitCode, result.Stdout, result.Stderr)
	}
	if result.Stdout != string(expected) {
		t.Errorf("skill output differs from SKILL.md\nstdout: %q\nwant: %q", result.Stdout, expected)
	}
	if result.Stderr != "" {
		t.Errorf("skill stderr = %q, want empty", result.Stderr)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("skill created configured home %s (stat error: %v)", home, err)
	}
	result = runProcess(t, 5*time.Second, map[string]string{
		"TINYAPPS_HOME": home,
	}, "skill", "extra")
	assertFailed(t, result)
}

func TestDeleteAppRemovesDataAndPreservesNeighbors(t *testing.T) {
	tests := []struct {
		name      string
		ref       string
		page      string
		db        string
		blobs     string
		seedData  bool
		neighbors []string
	}{
		{
			name:      "root app",
			ref:       "todo",
			page:      "web/apps/todo.html",
			db:        "data/todo.sqlite",
			blobs:     "data/todo/blobs",
			seedData:  true,
			neighbors: []string{"web/apps/keep.html", "data/keep.sqlite", "data/keep/blobs/keep"},
		},
		{
			name:      "nested app",
			ref:       "work/todo",
			page:      "web/work/apps/todo.html",
			db:        "web/work/data/todo.sqlite",
			blobs:     "web/work/data/todo/blobs",
			seedData:  true,
			neighbors: []string{"web/work/apps/keep.html", "web/work/data/keep.sqlite"},
		},
		{
			name:      "app without data",
			ref:       "todo",
			page:      "web/apps/todo.html",
			db:        "data/todo.sqlite",
			blobs:     "data/todo/blobs",
			neighbors: []string{"web/apps/keep.html"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			write := func(relative, content string) {
				t.Helper()
				path := filepath.Join(home, relative)
				if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
					t.Fatal(err)
				}
			}
			write(tt.page, "<p>todo</p>")
			if tt.seedData {
				write(tt.db, "database")
				write(tt.db+"-wal", "wal")
				write(tt.db+"-shm", "shm")
				write(filepath.Join(tt.blobs, "hash"), "blob")
				write(filepath.Join(tt.blobs, "hash.type"), "text/plain")
			}
			for _, neighbor := range tt.neighbors {
				write(neighbor, "keep:"+neighbor)
			}

			result := runProcess(t, 5*time.Second, map[string]string{
				"TINYAPPS_HOME": home,
				"TINYAPPS_PORT": "not-a-port",
			}, "delete", "apps", tt.ref)
			if result.ExitCode != 0 {
				t.Fatalf("delete exited %d\nstdout: %s\nstderr: %s", result.ExitCode, result.Stdout, result.Stderr)
			}
			if result.Stdout != "deleted app "+tt.ref+"\n" || result.Stderr != "" {
				t.Errorf("delete output stdout = %q stderr = %q", result.Stdout, result.Stderr)
			}

			removed := []string{tt.page, tt.db, tt.db + "-wal", tt.db + "-shm", tt.blobs}
			for _, relative := range removed {
				if _, err := os.Lstat(filepath.Join(home, relative)); !os.IsNotExist(err) {
					t.Errorf("%s still exists (stat error: %v)", relative, err)
				}
			}
			if tt.seedData {
				dataDir := filepath.Join(home, filepath.Dir(tt.blobs))
				info, err := os.Stat(dataDir)
				if err != nil || !info.IsDir() {
					t.Errorf("enclosing data directory %s missing after delete (err: %v)", dataDir, err)
				}
			}
			for _, neighbor := range tt.neighbors {
				data, err := os.ReadFile(filepath.Join(home, neighbor))
				if err != nil {
					t.Errorf("neighbor %s missing: %v", neighbor, err)
				} else if string(data) != "keep:"+neighbor {
					t.Errorf("neighbor %s changed to %q", neighbor, data)
				}
			}
		})
	}
}

func TestDeleteArtifactPreservesAppData(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	write := func(relative, content string) {
		t.Helper()
		path := filepath.Join(home, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	write("web/work/artifacts/report.html", "<p>report</p>")
	write("web/work/apps/report.html", "<p>app</p>")
	write("web/work/data/report.sqlite", "database")
	write("web/work/data/report/blobs/hash", "blob")

	result := runProcess(t, 5*time.Second, map[string]string{
		"TINYAPPS_HOME": home,
	}, "delete", "artifacts", "work/report")
	if result.ExitCode != 0 {
		t.Fatalf("delete exited %d\nstdout: %s\nstderr: %s", result.ExitCode, result.Stdout, result.Stderr)
	}
	if result.Stdout != "deleted artifact work/report\n" || result.Stderr != "" {
		t.Errorf("delete output stdout = %q stderr = %q", result.Stdout, result.Stderr)
	}
	if _, err := os.Lstat(filepath.Join(home, "web/work/artifacts/report.html")); !os.IsNotExist(err) {
		t.Errorf("artifact page still exists (stat error: %v)", err)
	}
	for relative, want := range map[string]string{
		"web/work/apps/report.html":       "<p>app</p>",
		"web/work/data/report.sqlite":     "database",
		"web/work/data/report/blobs/hash": "blob",
	} {
		data, err := os.ReadFile(filepath.Join(home, relative))
		if err != nil {
			t.Errorf("app file %s missing: %v", relative, err)
		} else if string(data) != want {
			t.Errorf("app file %s changed to %q", relative, data)
		}
	}
}

func TestDeleteRejectsInvalidAndMissingTargets(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		seedPage bool
	}{
		{"invalid kind", []string{"delete", "pages", "todo"}, true},
		{"invalid name", []string{"delete", "apps", "../todo"}, true},
		{"missing page with orphan data", []string{"delete", "apps", "todo"}, false},
		{"too few arguments", []string{"delete", "apps"}, true},
		{"too many arguments", []string{"delete", "apps", "todo", "extra"}, true},
		{"unknown flag", []string{"delete", "-x", "apps", "todo"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			write := func(relative, content string) {
				t.Helper()
				path := filepath.Join(home, relative)
				if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
					t.Fatal(err)
				}
			}
			if tt.seedPage {
				write("web/apps/todo.html", "<p>todo</p>")
			}
			write("data/todo.sqlite", "database")
			write("data/todo/blobs/hash", "blob")

			result := runProcess(t, 5*time.Second, map[string]string{
				"TINYAPPS_HOME": home,
			}, tt.args...)
			assertFailed(t, result)
			if result.Stdout != "" {
				t.Errorf("stdout = %q, want empty", result.Stdout)
			}
			if tt.seedPage {
				if data, err := os.ReadFile(filepath.Join(home, "web/apps/todo.html")); err != nil || string(data) != "<p>todo</p>" {
					t.Errorf("page not preserved: data = %q, err = %v", data, err)
				}
			}
			for relative, want := range map[string]string{
				"data/todo.sqlite":     "database",
				"data/todo/blobs/hash": "blob",
			} {
				data, err := os.ReadFile(filepath.Join(home, relative))
				if err != nil {
					t.Errorf("%s missing: %v", relative, err)
				} else if string(data) != want {
					t.Errorf("%s changed to %q", relative, data)
				}
			}
		})
	}
}

func TestDeleteFailureKeepsPageAndRetrySucceeds(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	write := func(relative, content string) {
		t.Helper()
		path := filepath.Join(home, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	write("web/apps/todo.html", "<p>todo</p>")
	write("data/todo/blobs/hash", "blob")
	blockedDB := filepath.Join(home, "data", "todo.sqlite")
	write("data/todo.sqlite/keep", "blocker")

	result := runProcess(t, 5*time.Second, map[string]string{
		"TINYAPPS_HOME": home,
	}, "delete", "apps", "todo")
	assertFailed(t, result)
	if result.Stdout != "" {
		t.Errorf("failed delete stdout = %q, want empty", result.Stdout)
	}
	if _, err := os.Stat(filepath.Join(home, "web/apps/todo.html")); err != nil {
		t.Errorf("page removed despite failure: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(home, "data/todo/blobs/hash")); err != nil || string(data) != "blob" {
		t.Errorf("blob changed after failed delete: data = %q, err = %v", data, err)
	}

	if err := os.RemoveAll(blockedDB); err != nil {
		t.Fatal(err)
	}
	result = runProcess(t, 5*time.Second, map[string]string{
		"TINYAPPS_HOME": home,
	}, "delete", "apps", "todo")
	if result.ExitCode != 0 {
		t.Fatalf("retry exited %d\nstdout: %s\nstderr: %s", result.ExitCode, result.Stdout, result.Stderr)
	}
	if result.Stdout != "deleted app todo\n" {
		t.Errorf("retry stdout = %q, want deleted app todo", result.Stdout)
	}
	for _, relative := range []string{"web/apps/todo.html", "data/todo.sqlite", "data/todo/blobs"} {
		if _, err := os.Lstat(filepath.Join(home, relative)); !os.IsNotExist(err) {
			t.Errorf("%s still exists after retry (stat error: %v)", relative, err)
		}
	}
}

func TestDeleteRejectsSymlinkedParentEscape(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside", "web", "work")
	for relative, content := range map[string]string{
		"apps/todo.html":       "<p>todo</p>",
		"data/todo.sqlite":     "database",
		"data/todo/blobs/hash": "blob",
	} {
		path := filepath.Join(outside, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	webDir := filepath.Join(home, "web")
	if err := os.MkdirAll(webDir, 0o777); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(webDir, "work")
	target, err := filepath.Rel(webDir, outside)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	result := runProcess(t, 5*time.Second, map[string]string{
		"TINYAPPS_HOME": home,
	}, "delete", "apps", "work/todo")
	assertFailed(t, result)
	if result.Stdout != "" {
		t.Errorf("stdout = %q, want empty", result.Stdout)
	}
	for relative, want := range map[string]string{
		"apps/todo.html":       "<p>todo</p>",
		"data/todo.sqlite":     "database",
		"data/todo/blobs/hash": "blob",
	} {
		data, err := os.ReadFile(filepath.Join(outside, relative))
		if err != nil {
			t.Errorf("outside file %s missing: %v", relative, err)
		} else if string(data) != want {
			t.Errorf("outside file %s changed to %q", relative, data)
		}
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("parent symlink changed: info = %v, err = %v", info, err)
	}
}

func TestScreenshotCapturesResponsivePages(t *testing.T) {
	if os.Getenv("TINYAPPS_TEST_BROWSER") != "1" {
		t.Skip("run make test-browser-go to run the browser check")
	}
	const responsiveCSS = `
<style>
  html, body { margin: 0; padding: 0; }
  body { height: 2000px; background: rgb(0, 0, 255); }
  @media (max-width: 600px) { body { background: rgb(255, 0, 0); } }
  @media (min-width: 601px) and (max-width: 1000px) { body { background: rgb(0, 255, 0); } }
  #status { position: absolute; left: 0; top: 0; width: 40px; height: 40px; background: rgb(255, 0, 255); }
</style>`
	const appPage = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">` + responsiveCSS + `
<style>#status { background: rgb(255, 255, 255); }</style>
<div id="status"></div>
<script>
(async () => {
  await new Promise((resolve) => setTimeout(resolve, 50));
  const rows = await app.sql("SELECT 'ok' AS value");
  if (rows[0].value === "ok") document.getElementById("status").style.background = "rgb(255, 0, 255)";
})();
</script>`
	const artifactPage = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">` + responsiveCSS + `
<div id="status"></div>`

	type expectedSize struct {
		width, height int
		background    [3]uint32
	}
	defaultSizes := []expectedSize{
		{390, 844, [3]uint32{0xffff, 0, 0}},
		{768, 1024, [3]uint32{0, 0xffff, 0}},
		{1440, 900, [3]uint32{0, 0, 0xffff}},
	}

	for _, tt := range []struct {
		name   string
		kind   string
		ref    string
		prefix string
		page   string
		args   []string
		sizes  []expectedSize
	}{
		{"app", "apps", "todo", "", appPage, nil, defaultSizes},
		{"prefixed artifact", "artifacts", "report", "/tinyapps", artifactPage, nil, defaultSizes},
		{"custom sizes", "apps", "todo", "", appPage, []string{"--size", "390x844,1440x900"}, []expectedSize{defaultSizes[0], defaultSizes[2]}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			page := filepath.Join(home, "web", tt.kind, tt.ref+".html")
			if err := os.MkdirAll(filepath.Dir(page), 0o777); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(page, []byte(tt.page), 0o666); err != nil {
				t.Fatal(err)
			}
			outDir := filepath.Join(t.TempDir(), "shots")
			cmdArgs := append([]string{"screenshot", tt.kind, tt.ref, outDir}, tt.args...)
			result := runProcess(t, 60*time.Second, map[string]string{
				"TINYAPPS_HOME":      home,
				"TINYAPPS_BASE_PATH": tt.prefix,
			}, cmdArgs...)
			if result.ExitCode != 0 || result.Stderr != "" {
				t.Fatalf("screenshot exited %d\nstdout: %s\nstderr: %s", result.ExitCode, result.Stdout, result.Stderr)
			}
			lines := strings.Split(strings.TrimSpace(result.Stdout), "\n")
			if len(lines) != len(tt.sizes) {
				t.Fatalf("printed %d paths, want %d: %q", len(lines), len(tt.sizes), result.Stdout)
			}
			entries, err := os.ReadDir(outDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != len(tt.sizes) {
				t.Errorf("wrote %d files, want %d", len(entries), len(tt.sizes))
			}
			base := tt.kind + "-" + strings.ReplaceAll(tt.ref, "/", "-")
			for i, size := range tt.sizes {
				path := filepath.Join(outDir, fmt.Sprintf("%s-%dx%d.png", base, size.width, size.height))
				if lines[i] != path {
					t.Errorf("path %d = %q, want %q", i, lines[i], path)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("read screenshot: %v", err)
				}
				img, err := png.Decode(bytes.NewReader(data))
				if err != nil {
					t.Fatalf("decode screenshot: %v", err)
				}
				if got := img.Bounds().Dx(); got != size.width {
					t.Errorf("width = %d, want %d", got, size.width)
				}
				if got := img.Bounds().Dy(); got < 2000 {
					t.Errorf("full-page height = %d, want at least 2000", got)
				}
				assertPixel(t, img, 10, 10, [3]uint32{0xffff, 0, 0xffff})
				assertPixel(t, img, size.width-10, 10, size.background)
			}
		})
	}
}

func assertPixel(t *testing.T, img image.Image, x, y int, want [3]uint32) {
	t.Helper()
	r, g, b, _ := img.At(x, y).RGBA()
	if got := [3]uint32{r, g, b}; got != want {
		t.Errorf("pixel (%d, %d) = %v, want %v", x, y, got, want)
	}
}
