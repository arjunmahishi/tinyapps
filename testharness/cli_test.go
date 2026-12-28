package testharness

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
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

func TestInvalidPortExitsWithError(t *testing.T) {
	result := runProcess(t, 5*time.Second, map[string]string{
		"TINYAPPS_HOME": filepath.Join(t.TempDir(), "home"),
		"TINYAPPS_PORT": "not-a-port",
	})
	assertFailed(t, result)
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
