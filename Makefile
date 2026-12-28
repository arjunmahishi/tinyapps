# Runs a tool from a PyPI package in a throwaway env: uvx if installed, else pipx.
RUN = $(if $(shell command -v uvx),uvx --from,pipx run --spec)

.PHONY: release
release:
	@test -z "$$(git status --porcelain)" || { echo "release: commit or stash your changes first"; exit 1; }
	python3 -m unittest test_server
	rm -rf build dist
	$(RUN) build pyproject-build
	$(RUN) twine twine check dist/*
	$(RUN) twine twine upload dist/*

# End-to-end test in the installed Google Chrome; Playwright lives in a throwaway venv.
.PHONY: test-browser
test-browser:
	python3 -m venv .venv-test
	.venv-test/bin/pip install -q playwright
	.venv-test/bin/python -m unittest test_browser

# The same browser check against the Go executable.
.PHONY: test-browser-go
test-browser-go:
	test -x .venv-test/bin/python || python3 -m venv .venv-test
	.venv-test/bin/pip install -q playwright
	TINYAPPS_BROWSER_PYTHON=$(CURDIR)/.venv-test/bin/python go test ./testharness -run TestBrowserSDK -v
