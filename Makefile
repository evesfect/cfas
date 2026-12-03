SHELL := bash

# Every Go module in the repository, e.g. workreg validator.
MODULES := $(patsubst %/go.mod,%,$(wildcard */go.mod))
# Pinned test runner; `go run` downloads and caches it on first use.
GOTESTSUM := go run gotest.tools/gotestsum@v1.13.0

.PHONY: test
# Runs every module's tests and the hub-web tests fresh, printing each test's result as it finishes.
test:
	@status=0; \
	for m in $(MODULES); do \
		echo "== $$m"; \
		(cd $$m && $(GOTESTSUM) --format testname -- -count=1 ./...) || status=1; \
	done; \
	echo "== hub-web"; \
	(cd hub-web && npx vitest run --reporter=verbose) || status=1; \
	exit $$status
