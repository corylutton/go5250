# Makefile for building, testing, and releasing the go5250 project
NAME := go5250
COMMAND := ./cmd/$(NAME)
VERSION ?= $(shell git describe --tags --always --dirty)
GOOS ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)
EXE := $(if $(filter windows,$(GOOS)),.exe,)
OUTPUT ?= dist/$(NAME)$(EXE)
LDFLAGS := -s -w -X main.version=$(VERSION)
PLATFORMS := linux-amd64 linux-arm64 windows-amd64 windows-arm64

.PHONY: all build test vet clean release release-archive

all: test build

build:
	@mkdir -p $(dir $(OUTPUT))
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -trimpath -ldflags "$(LDFLAGS)" -o "$(OUTPUT)" $(COMMAND)

test:
	go test ./...

vet:
	go vet ./...

release: clean
	@set -e; \
	for target in $(PLATFORMS); do \
		os=$${target%-*}; \
		arch=$${target##*-}; \
		$(MAKE) --no-print-directory release-archive VERSION="$(VERSION)" GOOS="$$os" GOARCH="$$arch"; \
	done; \
	cd dist && sha256sum $(NAME)_$(VERSION)_*.tar.gz $(NAME)_$(VERSION)_*.exe > SHA256SUMS

release-archive: build
	@set -e; \
	archive=$(NAME)_$(VERSION)_$(GOOS)_$(GOARCH); \
	if [ "$(GOOS)" = "windows" ]; then \
		mv "dist/$(NAME).exe" "dist/$$archive.exe"; \
	else \
		(cd dist && tar -czf "$$archive.tar.gz" "$(NAME)"); \
		rm "dist/$(NAME)"; \
	fi; \

clean:
	rm -rf dist
