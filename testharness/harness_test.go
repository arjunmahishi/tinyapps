package testharness

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var binaryPath string

func TestMain(m *testing.M) {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		fmt.Fprintln(os.Stderr, "cannot locate integration test directory")
		os.Exit(1)
	}
	root := filepath.Dir(filepath.Dir(currentFile))
	dir, err := os.MkdirTemp("", "tinyapps-integration-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binaryPath = filepath.Join(dir, "tinyapps")
	build := exec.Command("go", "build", "-o", binaryPath, "./cmd/tinyapps")
	build.Dir = root
	build.Env = cleanEnv(map[string]string{"CGO_ENABLED": "0"})
	if output, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build tinyapps: %v\n%s", err, output)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}

	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type Server struct {
	Home       string
	BaseURL    string
	Port       int
	cmd        *exec.Cmd
	stdoutPath string
	stderrPath string
	done       chan struct{}
	waitErr    error
	stopOnce   sync.Once
}

func startServer(t *testing.T) *Server {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	return launchServer(t, map[string]string{
		"TINYAPPS_HOME": home,
		"TINYAPPS_HOST": "127.0.0.1",
		"TINYAPPS_PORT": strconv.Itoa(freePort(t)),
	})
}

func launchServer(t *testing.T, overrides map[string]string) *Server {
	t.Helper()
	portText, ok := overrides["TINYAPPS_PORT"]
	if !ok {
		t.Fatal("launchServer requires TINYAPPS_PORT in env overrides")
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("invalid test port %q: %v", portText, err)
	}

	workDir := t.TempDir()
	stdoutPath := filepath.Join(workDir, "stdout.log")
	stderrPath := filepath.Join(workDir, "stderr.log")
	stdout, err := os.Create(stdoutPath)
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.Create(stderrPath)
	if err != nil {
		stdout.Close()
		t.Fatal(err)
	}

	cmd := exec.Command(binaryPath)
	cmd.Env = cleanEnv(overrides)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		stdout.Close()
		stderr.Close()
		t.Fatal(err)
	}
	stdout.Close()
	stderr.Close()

	server := &Server{
		Home:       overrides["TINYAPPS_HOME"],
		BaseURL:    fmt.Sprintf("http://127.0.0.1:%d", port),
		Port:       port,
		cmd:        cmd,
		stdoutPath: stdoutPath,
		stderrPath: stderrPath,
		done:       make(chan struct{}),
	}
	go func() {
		server.waitErr = cmd.Wait()
		close(server.done)
	}()
	t.Cleanup(server.Stop)
	server.waitReady(t)
	return server
}

func (s *Server) waitReady(t *testing.T) {
	t.Helper()
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port))
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case <-s.done:
			t.Fatalf("server exited early: %v\nstdout: %s\nstderr: %s", s.waitErr, s.Stdout(), s.Stderr())
		default:
		}
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not listen on %s\nstdout: %s\nstderr: %s", address, s.Stdout(), s.Stderr())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *Server) Stop() {
	s.stopOnce.Do(func() {
		select {
		case <-s.done:
			return
		default:
		}
		_ = s.cmd.Process.Kill()
		<-s.done
	})
}

func (s *Server) Stdout() string {
	return readLog(s.stdoutPath)
}

func (s *Server) Stderr() string {
	return readLog(s.stderrPath)
}

func (s *Server) WaitForOutput(t *testing.T, expected string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if strings.Contains(s.Stdout(), expected) {
			return
		}
		select {
		case <-s.done:
			t.Fatalf("startup line %q missing\nstdout: %s\nstderr: %s", expected, s.Stdout(), s.Stderr())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("startup line %q missing\nstdout: %s\nstderr: %s", expected, s.Stdout(), s.Stderr())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

func (s *Server) Request(t *testing.T, method, path string, body []byte, headers map[string]string) Response {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequest(method, s.BaseURL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range headers {
		if strings.EqualFold(key, "Host") {
			request.Host = value
			continue
		}
		request.Header.Set(key, value)
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return Response{Status: response.StatusCode, Header: response.Header, Body: data}
}

func (s *Server) Get(t *testing.T, path string) Response {
	t.Helper()
	return s.Request(t, http.MethodGet, path, nil, nil)
}

type ProcessResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

func runProcess(t *testing.T, timeout time.Duration, overrides map[string]string, args ...string) ProcessResult {
	t.Helper()
	cmd := exec.Command(binaryPath, args...)
	cmd.Env = cleanEnv(overrides)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("wait for process: %v", err)
			}
			code = exitErr.ExitCode()
		}
		return ProcessResult{ExitCode: code, Stdout: stdout.String(), Stderr: stderr.String()}
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("process did not exit within %s\nstdout: %s\nstderr: %s", timeout, stdout.String(), stderr.String())
		return ProcessResult{}
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func cleanEnv(overrides map[string]string) []string {
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "TINYAPPS_") {
			continue
		}
		if _, overridden := overrides[key]; overridden {
			continue
		}
		env = append(env, entry)
	}
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		env = append(env, key+"="+overrides[key])
	}
	return env
}

func readLog(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("<read %s: %v>", path, err)
	}
	return string(data)
}
