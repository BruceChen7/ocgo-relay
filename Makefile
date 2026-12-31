SHELL := /bin/bash

APP_NAME := OCGoRelay
VERSION := 0.1.0
BUILD_DIR := dist/$(APP_NAME)-$(VERSION)-macos_arm64
APP := $(BUILD_DIR)/$(APP_NAME).app

.PHONY: deps check test build dev run install clean

deps:
	mise install

check:
	go tool nsgo check

test:
	go tool nsgo test . ./internal/...

build:
	go tool nsgo build -target macos_arm64 -sign -

dev:
	go tool nsgo dev

run: build
	@osascript -e 'tell application id "dev.mingchen.ocgorelay" to quit' >/dev/null 2>&1 || true
	@for i in 1 2 3 4 5; do pgrep -x $(APP_NAME) >/dev/null || break; sleep 0.2; done
	@pkill -x $(APP_NAME) 2>/dev/null || true
	@sleep 0.2
	open "$(APP)"

install: build
	@osascript -e 'tell application id "dev.mingchen.ocgorelay" to quit' >/dev/null 2>&1 || true
	@for i in 1 2 3 4 5; do pgrep -x $(APP_NAME) >/dev/null || break; sleep 0.2; done
	@pkill -x $(APP_NAME) 2>/dev/null || true
	@rm -rf /Applications/$(APP_NAME).app
	@cp -R "$(APP)" /Applications/$(APP_NAME).app
	open /Applications/$(APP_NAME).app

clean:
	rm -rf dist
