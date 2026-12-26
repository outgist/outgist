SHELL := /bin/sh
BIN_DIR := bin
BIN := $(BIN_DIR)/sqz
VERSION ?= 0.1.0
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X github.com/sqz-dev/sqz/internal/version.Version=$(VERSION) \
	-X github.com/sqz-dev/sqz/internal/version.Commit=$(COMMIT) \
	-X github.com/sqz-dev/sqz/internal/version.Date=$(DATE)

.PHONY: build test vet fmt bench bench-smoke baseline cases install cross clean

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/sqz

install:
	go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/sqz

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l .

bench: build
	go run ./bench -bin ./$(BIN) -md bench/report.md -json bench/results.json

bench-smoke:
	go run ./bench -check bench/baseline.json

baseline:
	go run ./bench -cases 20 -baseline bench/baseline.json

cases:
	go run ./bench -write-cases bench/cases.jsonl

# Cross-compile release binaries locally (same matrix as .goreleaser.yaml).
cross:
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/sqz_linux_amd64/sqz      ./cmd/sqz
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/sqz_linux_arm64/sqz      ./cmd/sqz
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/sqz_darwin_amd64/sqz     ./cmd/sqz
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/sqz_darwin_arm64/sqz     ./cmd/sqz
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/sqz_windows_amd64/sqz.exe ./cmd/sqz
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/sqz_windows_arm64/sqz.exe ./cmd/sqz

clean:
	rm -rf bin dist
