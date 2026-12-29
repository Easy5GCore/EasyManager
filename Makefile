# Release builds are tagged vX.Y.Z; match only those so other tags never name a build.
VERSION ?= $(shell git describe --tags --match 'v*' --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X github.com/Easy5GCore/EasyManager/internal/version.Version=$(VERSION) -X github.com/Easy5GCore/EasyManager/internal/version.Commit=$(COMMIT)
GOFLAGS := -trimpath
BINS    := easymanager-api easymanagerctl

.PHONY: all build web go vet lint test openapi clean dist

all: build

build: web go

go:
	@mkdir -p bin
	@for b in $(BINS); do CGO_ENABLED=0 go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o bin/$$b ./cmd/$$b || exit 1; done

# web builds the GUI into web/dist (embedded in easymanager-api by web/embed.go).
web:
	@if [ -f web/package.json ]; then cd web && npm ci && npm run build; \
	else echo "web/package.json is missing: web build skipped (easymanager-api embeds web/dist as it is)"; fi

vet:
	go vet ./...

lint: vet
	@command -v staticcheck >/dev/null && staticcheck ./... || echo "staticcheck not installed; skipped"

test:
	go test ./...
	scripts/test-install-answers.sh
	scripts/test-units.sh

# openapi regenerates the API spec and the web client's types from the
# handlers (run after any API change).
openapi:
	go run ./cmd/easymanager-api -openapi > api/openapi.json
	@if [ -f web/package.json ]; then cd web && npm run gen:api; \
	else echo "web/package.json is missing: web client types not generated"; fi

# dist builds the release tarball: extract it on the target and run
# sudo ./install.sh.
DIST := dist/easymanager-$(VERSION)-linux-amd64
dist: build
	rm -rf $(DIST) $(DIST).tar.gz
	mkdir -p $(DIST)/bin $(DIST)/packaging/coredump
	cp $(addprefix bin/,$(BINS)) $(DIST)/bin/
	cp -r packaging/systemd packaging/etc packaging/sql $(DIST)/packaging/
	install -m 0755 packaging/coredump/setup-coredump.sh $(DIST)/packaging/coredump/
	install -m 0755 packaging/answers.sh $(DIST)/packaging/answers.sh
	install -m 0755 packaging/install.sh $(DIST)/install.sh
	echo $(VERSION) > $(DIST)/VERSION
	$(DIST)/bin/easymanagerctl release manifest --dir $(DIST) --product easymanager --version $(VERSION) --commit "$$(git rev-parse HEAD 2>/dev/null || true)"
	tar -C dist -czf $(DIST).tar.gz $(notdir $(DIST))
	rm -rf $(DIST)
	@echo $(DIST).tar.gz

clean:
	rm -rf bin dist
