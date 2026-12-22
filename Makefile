# apps/ is embedded in the launcher (as a tar, see internal/assets), so the binary runs from anywhere.
# CGO is off, so it is statically linked as well.
GO_SOURCES := go.mod $(shell find cmd internal -name '*.go' -not -name '*_test.go')
APPS_TAR := internal/assets/apps.tar

.PHONY: build
build: app-sandbox

app-sandbox: $(GO_SOURCES) $(APPS_TAR)
	CGO_ENABLED=0 go build -trimpath -o $@ ./cmd/sandbox

# Reproducible, so the unpacked version (a hash of it) changes only with the contents.
$(APPS_TAR): $(shell find apps)
	tar -C apps --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner \
	    --exclude='*.new' -cf $@ .

.PHONY: test
test: $(APPS_TAR)
	go test ./...
	cd apps/claude-code/helpers && go test ./...
