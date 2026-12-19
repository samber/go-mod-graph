.DEFAULT_GOAL := build

APP_DIR := app
SERVER_DIR := server
EMBED_DIR := $(SERVER_DIR)/internal/spa/dist
BIN := $(SERVER_DIR)/bin/server

.PHONY: web embed build test lint run

# Build the SPA with Vite.
web:
	cd $(APP_DIR) && npm ci && npm run build

# Copy app/dist into the directory the server embeds; keep the tracked .gitkeep placeholder.
embed: web
	find $(EMBED_DIR) -mindepth 1 -depth ! -name .gitkeep -delete
	cp -R $(APP_DIR)/dist/. $(EMBED_DIR)/

# SPA build, copy, then Go build: one binary serving the SPA, /proxy, /health and /metrics.
build: embed
	cd $(SERVER_DIR) && go build -trimpath -o bin/server .

test:
	cd $(SERVER_DIR) && go test -race -count=1 ./...

lint:
	cd $(SERVER_DIR) && test -z "$$(gofmt -l .)" && go vet ./... && golangci-lint run ./...

run: build
	PORT=8080 $(BIN)
