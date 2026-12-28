.PHONY: build build-linux
build:
	mkdir -p dist
	CGO_ENABLED=0 go build -o dist/tinyapps ./cmd/tinyapps

build-linux:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/tinyapps-linux-amd64 ./cmd/tinyapps

# End-to-end test in the installed Google Chrome.
.PHONY: test-browser-go
test-browser-go:
	TINYAPPS_TEST_BROWSER=1 go test ./testharness -run '^TestBrowserSDK$$' -count=1 -v
