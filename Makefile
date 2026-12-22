# The launcher has to live in the checkout: it finds apps/<name>/ next to itself.
GO_SOURCES := go.mod $(shell find cmd internal -name '*.go' -not -name '*_test.go')

.PHONY: build
build: app-sandbox

app-sandbox: $(GO_SOURCES)
	go build -o $@ ./cmd/sandbox

.PHONY: test
test:
	go test ./...
	cd apps/claude-code/helpers && go test ./...
