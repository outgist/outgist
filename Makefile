SHELL := /bin/sh
BIN_DIR := bin
BIN := $(BIN_DIR)/outgist
VERSION ?= 0.1.0
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X github.com/outgist/outgist/internal/version.Version=$(VERSION) \
	-X github.com/outgist/outgist/internal/version.Commit=$(COMMIT) \
	-X github.com/outgist/outgist/internal/version.Date=$(DATE)

.PHONY: build test vet fmt bench bench-smoke baseline cases install cross clean

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/outgist

install:
	go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/outgist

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
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/outgist_linux_amd64/outgist      ./cmd/outgist
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/outgist_linux_arm64/outgist      ./cmd/outgist
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/outgist_darwin_amd64/outgist     ./cmd/outgist
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/outgist_darwin_arm64/outgist     ./cmd/outgist
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/outgist_windows_amd64/outgist.exe ./cmd/outgist
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/outgist_windows_arm64/outgist.exe ./cmd/outgist

clean:
	rm -rf bin dist
