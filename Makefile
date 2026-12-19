SHELL := /bin/sh

DAEMON_DIR := daemon
MACOS_DIR := macos
APP_BUNDLE := dist/AIMeter.app

.PHONY: daemon once run daemon-test daemon-race daemon-vet app app-run app-test check clean

## Construye el binario del daemon (arm64, sin cgo)
daemon:
	cd $(DAEMON_DIR) && go build -trimpath -ldflags="-s -w" -o bin/aimeterd ./cmd/aimeterd

## Ejecuta un scan local, imprime el UsageResponse JSON y sale
once: daemon
	./$(DAEMON_DIR)/bin/aimeterd --once

## Levanta el daemon en 127.0.0.1:48123
run: daemon
	./$(DAEMON_DIR)/bin/aimeterd

daemon-test:
	cd $(DAEMON_DIR) && go test ./...

daemon-race:
	cd $(DAEMON_DIR) && go test -race ./...

daemon-vet:
	cd $(DAEMON_DIR) && go vet ./...

## Arma dist/AIMeter.app con Info.plist (LSUIElement), binario Swift y aimeterd en Contents/MacOS
app: daemon
	cd $(MACOS_DIR) && swift build -c release --product AIMeter
	./$(MACOS_DIR)/scripts/bundle-app.sh

## Abre la app recién armada
app-run: app
	open $(APP_BUNDLE)

## Checks de AIMeterCore (modelos, formatos, UsageStore con mocks)
app-test:
	cd $(MACOS_DIR) && swift run AIMeterCoreSelfCheck

## Verificación completa: vet + tests Go con -race + checks Swift
check: daemon-vet daemon-race app-test

clean:
	rm -rf $(DAEMON_DIR)/bin $(MACOS_DIR)/.build dist
