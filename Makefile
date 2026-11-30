# Tesserae for reMarkable: build, test and deploy.
#
#   make test        unit tests, vet, formatting, QML lint
#   make build       both device bundles under dist/
#   make deploy      copy the bundle for the tablet's architecture over SSH
#   make mock        run the Tesserae mock server on 127.0.0.1:9988
#
# Requires Go 1.22+ (the pinned toolchain is fetched automatically) and Qt 6
# for rcc and qmllint. On macOS: brew install go qt

VERSION ?= $(shell cat VERSION)
TABLET  ?= root@10.11.99.1
QT_BIN  ?= $(shell for d in /opt/homebrew/opt/qt/bin /usr/local/opt/qt/bin /usr/lib/qt6/bin /usr/lib/x86_64-linux-gnu/qt6/bin; do [ -x $$d/qmllint ] && echo $$d && break; done)
RCC     ?= $(shell for c in $(QT_BIN)/rcc $(QT_BIN)/../share/qt/libexec/rcc $(QT_BIN)/../libexec/rcc $(QT_BIN)/../rcc /usr/lib/qt6/libexec/rcc /usr/lib/qt6/rcc; do [ -x $$c ] && echo $$c && break; done)
QMLLINT ?= $(QT_BIN)/qmllint
GOFLAGS  = -buildvcs=false -trimpath
LDFLAGS  = -s -w -X main.version=$(VERSION)
DIST     = dist

.PHONY: all test lint build bundle-aarch64 bundle-arm32 deploy mock clean check-tools release

all: test build

check-tools:
	@command -v go >/dev/null || { echo "Go is required: https://go.dev/dl/"; exit 1; }
	@[ -x "$(RCC)" ] || { echo "Qt rcc not found (set RCC=/path/to/rcc). On macOS: brew install qt"; exit 1; }

test:
	@test -z "$$(gofmt -l backend)" || { echo "Run gofmt on:"; gofmt -l backend; exit 1; }
	go vet ./...
	go test ./...
	@if [ -x "$(QMLLINT)" ]; then $(QMLLINT) -W 0 -I tests/qml-stubs app/ui/Tesserae.qml; else echo "qmllint not found, skipping QML lint"; fi

lint: test

# The Paper Pro is 64-bit ARM; the reMarkable 1 and 2 are 32-bit.
build: check-tools bundle-aarch64 bundle-arm32
	@echo "Bundles ready under $(DIST)/"

define make-bundle
	rm -rf $(DIST)/$(1)
	mkdir -p $(DIST)/$(1)/backend $(DIST)/$(1)/scripts
	GOOS=linux GOARCH=$(2) GOARM=$(3) CGO_ENABLED=0 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(DIST)/$(1)/backend/entry ./backend/cmd/tesserae-remarkable
	cp app/manifest.json app/icon.png $(DIST)/$(1)/
	cp app/scripts/brightness_guard.sh $(DIST)/$(1)/scripts/
	chmod 0755 $(DIST)/$(1)/backend/entry $(DIST)/$(1)/scripts/brightness_guard.sh
	cd app && $(RCC) --binary -o ../$(DIST)/$(1)/resources.rcc application.qrc
	@for f in manifest.json icon.png resources.rcc backend/entry scripts/brightness_guard.sh; do [ -s $(DIST)/$(1)/$$f ] || { echo "bundle $(1) is missing $$f"; exit 1; }; done
endef

bundle-aarch64:
	$(call make-bundle,tesserae-remarkable-app,arm64,)

bundle-arm32:
	$(call make-bundle,tesserae-remarkable-app-arm32,arm,7)

# Copies the bundle that matches the tablet, using the AppLoad directory that
# is already there. Existing settings, cache and pairing are kept.
deploy: build
	./scripts/deploy.sh "$(TABLET)"

mock:
	go run ./backend/cmd/tesserae-mock -listen 127.0.0.1:9988 -register-after 2 -format gray4

integration:
	CGO_ENABLED=0 go build $(GOFLAGS) -ldflags "-s -w -X main.version=integration" -o /tmp/tesserae-backend ./backend/cmd/tesserae-remarkable
	CGO_ENABLED=0 go build $(GOFLAGS) -ldflags "-s -w" -o /tmp/tesserae-mock ./backend/cmd/tesserae-mock
	python3 tests/appload_harness.py /tmp/tesserae-backend /tmp/tesserae-mock

release: test build
	mkdir -p release
	cd $(DIST) && tar -czf ../release/tesserae-remarkable-$(VERSION)-aarch64.tar.gz tesserae-remarkable-app
	cd $(DIST) && tar -czf ../release/tesserae-remarkable-$(VERSION)-arm32.tar.gz tesserae-remarkable-app-arm32
	cd release && shasum -a 256 *.tar.gz > SHA256SUMS.txt
	@echo "Release archives under release/"

clean:
	rm -rf $(DIST) release
