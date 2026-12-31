.PHONY: build build-linux
build:
	mkdir -p dist
	CGO_ENABLED=0 go build -o dist/tinyapps ./cmd/tinyapps

build-linux:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/tinyapps-linux-amd64 ./cmd/tinyapps

# End-to-end tests in the installed Google Chrome.
.PHONY: test-browser-go
test-browser-go:
	TINYAPPS_TEST_BROWSER=1 go test ./testharness -run '^(TestBrowserSDK|TestScreenshotCapturesResponsivePages)$$' -count=1 -v
