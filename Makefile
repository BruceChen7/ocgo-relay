SHELL := /bin/bash

APP_NAME := OCGoRelay
VERSION := 0.1.0
BUILD_DIR := dist/$(APP_NAME)-$(VERSION)-macos_arm64
APP := $(BUILD_DIR)/$(APP_NAME).app

.PHONY: deps check test build dev run clean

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
	open "$(APP)"

clean:
	rm -rf dist
