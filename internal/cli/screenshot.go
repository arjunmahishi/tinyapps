package cli

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/arjunmahishi/tinyapps/internal/core"
	"github.com/arjunmahishi/tinyapps/internal/server"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

type viewport struct {
	width  int64
	height int64
}

var screenshotViewports = []viewport{
	{390, 844},
	{768, 1024},
	{1440, 900},
}

type viewportList []viewport

func (v *viewportList) String() string {
	parts := make([]string, 0, len(*v))
	for _, vp := range *v {
		parts = append(parts, fmt.Sprintf("%dx%d", vp.width, vp.height))
	}
	return strings.Join(parts, ",")
}

func (v *viewportList) Set(raw string) error {
	for entry := range strings.SplitSeq(raw, ",") {
		part := strings.TrimSpace(entry)
		widthText, heightText, ok := strings.Cut(part, "x")
		if !ok {
			return fmt.Errorf("invalid size %q: expected WIDTHxHEIGHT", part)
		}
		width, widthErr := strconv.ParseInt(widthText, 10, 64)
		height, heightErr := strconv.ParseInt(heightText, 10, 64)
		if widthErr != nil || heightErr != nil || width <= 0 || height <= 0 {
			return fmt.Errorf("invalid size %q: expected WIDTHxHEIGHT", part)
		}
		*v = append(*v, viewport{width, height})
	}
	return nil
}

func screenshotCommand() command {
	var sizes viewportList
	return command{
		name:       "screenshot",
		summary:    "Capture full-page screenshots at several viewport sizes",
		help:       "Capture full-page screenshots at one or more viewport sizes. --size takes WIDTHxHEIGHT and may be repeated or comma-separated; it defaults to 390x844, 768x1024, and 1440x900.",
		required:   []string{"<apps|artifacts>", "<name>"},
		optional:   []string{"dir"},
		flagsUsage: "[--size WxH[,WxH...]]",
		setupFlags: func(flags *flag.FlagSet) {
			sizes = nil
			flags.Var(&sizes, "size", "viewport size as WIDTHxHEIGHT")
		},
		run: func(args []string) error {
			return screenshotPage(args, sizes)
		},
	}
}

var scriptInsertTags = []*regexp.Regexp{
	regexp.MustCompile(`(?is)<head\b[^>]*>`),
	regexp.MustCompile(`(?is)<!doctype[^>]*>`),
}

//go:embed screenshot-sdk.html
var screenshotSDK string

func screenshotPage(args []string, sizes viewportList) error {
	if len(sizes) == 0 {
		sizes = screenshotViewports
	}
	home, err := resolveHome()
	if err != nil {
		return err
	}
	basePath, err := resolveBasePath()
	if err != nil {
		return err
	}
	kind, ref := args[0], args[1]
	page, err := readPage(home, kind, ref)
	if err != nil {
		return err
	}
	outDir := "."
	if len(args) > 2 {
		outDir = args[2]
	}
	outDir, err = filepath.Abs(outDir)
	if err != nil {
		return fmt.Errorf("resolve output directory: %w", err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer listener.Close()
	origin := "http://" + listener.Addr().String()

	serverHandler, err := server.New(home, nil, basePath)
	if err != nil {
		return err
	}
	defer serverHandler.Close()

	api := basePath + "/api/apps/" + ref
	framePath := basePath + "/apps/" + ref + "/frame"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if kind == core.KindApps && r.Method == http.MethodGet && r.URL.Path == framePath {
			header := w.Header()
			header.Set("Content-Type", "text/html; charset=utf-8")
			header.Set("Cache-Control", "no-store")
			header.Set("X-Content-Type-Options", "nosniff")
			header.Set("Content-Security-Policy", fmt.Sprintf("connect-src %s%s/; form-action 'none'", origin, api))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(injectScript(page, directSDK(ref, origin+api)))
			return
		}
		serverHandler.ServeHTTP(w, r)
	})
	go func() { _ = http.Serve(listener, handler) }()

	pageURL := origin + basePath + "/" + kind + "/" + ref
	if kind == core.KindApps {
		pageURL += "/frame"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.Flag("hide-scrollbars", true))
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	if _, err := chromedp.Run(browserCtx, chromedp.Title()); err != nil {
		return fmt.Errorf("start Chrome (Google Chrome or Chromium is required): %w", err)
	}

	type screenshot struct {
		name string
		data []byte
	}
	var shots []screenshot
	baseName := kind + "-" + strings.ReplaceAll(ref, "/", "-")
	for _, vp := range sizes {
		data, err := capturePage(browserCtx, pageURL, vp)
		if err != nil {
			return err
		}
		shots = append(shots, screenshot{
			name: fmt.Sprintf("%s-%dx%d.png", baseName, vp.width, vp.height),
			data: data,
		})
	}

	if err := os.MkdirAll(outDir, 0o777); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	for _, shot := range shots {
		path := filepath.Join(outDir, shot.name)
		if err := os.WriteFile(path, shot.data, 0o666); err != nil {
			return fmt.Errorf("write screenshot: %w", err)
		}
		if _, err := fmt.Fprintln(os.Stdout, path); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	return nil
}

func capturePage(ctx context.Context, url string, vp viewport) ([]byte, error) {
	activity := &networkActivity{active: make(map[network.RequestID]struct{})}
	listenCtx, stopListening := context.WithCancel(ctx)
	defer stopListening()
	if err := chromedp.Listen(listenCtx, activity.handle); err != nil {
		return nil, fmt.Errorf("listen for network events: %w", err)
	}
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(vp.width, vp.height)); err != nil {
		return nil, fmt.Errorf("set viewport %dx%d: %w", vp.width, vp.height, err)
	}
	response, err := chromedp.Run(ctx, chromedp.NavigateResponse(url))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", url, err)
	}
	if response.Status != http.StatusOK {
		return nil, fmt.Errorf("open %s: %s", url, response.StatusText)
	}
	if err := activity.waitIdle(ctx); err != nil {
		return nil, err
	}
	if err := chromedp.Do(ctx, chromedp.Evaluate[chromedp.Void](
		`document.fonts.ready.then(() => new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r))))`,
		chromedp.EvalAwaitPromise,
	)); err != nil {
		return nil, fmt.Errorf("wait for page paint: %w", err)
	}
	data, err := chromedp.Run(ctx, chromedp.FullScreenshot(100))
	if err != nil {
		return nil, fmt.Errorf("capture screenshot: %w", err)
	}
	return data, nil
}

type networkActivity struct {
	mu     sync.Mutex
	active map[network.RequestID]struct{}
	last   time.Time
}

func (a *networkActivity) handle(ev any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch ev := ev.(type) {
	case *network.EventRequestWillBeSent:
		a.active[ev.RequestID] = struct{}{}
	case *network.EventLoadingFinished:
		delete(a.active, ev.RequestID)
	case *network.EventLoadingFailed:
		delete(a.active, ev.RequestID)
	default:
		return
	}
	a.last = time.Now()
}

func (a *networkActivity) waitIdle(ctx context.Context) error {
	graceUntil := time.Now().Add(100 * time.Millisecond)
	deadline := time.Now().Add(2 * time.Second)
	for {
		now := time.Now()
		a.mu.Lock()
		idle := len(a.active) == 0 && a.last.Before(now.Add(-100*time.Millisecond))
		a.mu.Unlock()
		if idle && !now.Before(graceUntil) {
			return nil
		}
		// Polling pages may never go idle; capture them after the timeout.
		if now.After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func readPage(home, kind, ref string) ([]byte, error) {
	page, err := core.PagePath(home, kind, ref)
	if err != nil {
		return nil, err
	}
	webDir := filepath.Join(home, "web")
	web, err := os.OpenRoot(webDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, missingPage(kind, ref)
		}
		return nil, fmt.Errorf("open web root: %w", err)
	}
	defer web.Close()
	rel, err := filepath.Rel(webDir, page)
	if err != nil {
		return nil, fmt.Errorf("resolve page path: %w", err)
	}
	file, err := web.Open(rel)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, missingPage(kind, ref)
		}
		return nil, fmt.Errorf("read page: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect page: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, missingPage(kind, ref)
	}
	return io.ReadAll(file)
}

func missingPage(kind, ref string) error {
	noun := "artifact"
	if kind == core.KindApps {
		noun = "app"
	}
	return fmt.Errorf("no such %s: %s", noun, ref)
}

func injectScript(page []byte, script string) []byte {
	for _, pattern := range scriptInsertTags {
		if loc := pattern.FindIndex(page); loc != nil {
			out := make([]byte, 0, len(page)+len(script))
			out = append(out, page[:loc[1]]...)
			out = append(out, script...)
			out = append(out, page[loc[1]:]...)
			return out
		}
	}
	return append([]byte(script), page...)
}

func directSDK(name, api string) string {
	return strings.NewReplacer(
		"__API__", strconv.Quote(api),
		"__NAME__", strconv.Quote(name),
	).Replace(screenshotSDK)
}
