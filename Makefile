.DEFAULT_GOAL := help
.PHONY: help build build-all install test-ut test-it build-image clean

GO ?= go
GOOS ?= $(shell $(GO) env GOOS)
GOARCH ?= $(shell $(GO) env GOARCH)
BUILD_FLAGS ?= -trimpath
TEST_FLAGS ?= -race

GO_PACKAGES := ./... ./pkg/bridge/... ./pkg/relay/server/...
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64
BIN_DIR = bin/$(GOOS)-$(GOARCH)
EXE = $(if $(filter windows,$(GOOS)),.exe)

IMAGE_PREFIX ?= mcp-relay
IMAGE_TAG ?= dev
BRIDGE_IMAGE ?= $(IMAGE_PREFIX)-bridge:$(IMAGE_TAG)
SERVER_IMAGE ?= $(IMAGE_PREFIX)-server:$(IMAGE_TAG)

help:
	@printf '%s\n' \
		'  make build        Build bridge and server for GOOS/GOARCH' \
		'  make build-all    Build both for Linux, macOS, and Windows' \
		'  make install      Install both programs with go install' \
		'  make test-ut      Run Go tests and vet across all modules' \
		'  make test-it      Run the Docker smoke test with local images' \
		'  make build-image  Build the local bridge and server images' \
		'  make clean        Remove binaries under bin/'

build:
	@mkdir -p "$(BIN_DIR)"
	GOOS=$(GOOS) GOARCH=$(GOARCH) $(GO) build $(BUILD_FLAGS) -o "$(BIN_DIR)/mcp-relay-bridge$(EXE)" ./pkg/bridge
	GOOS=$(GOOS) GOARCH=$(GOARCH) $(GO) build $(BUILD_FLAGS) -o "$(BIN_DIR)/mcp-relay-server$(EXE)" ./pkg/relay/server

build-all:
	@set -e; for platform in $(PLATFORMS); do \
		$(MAKE) --no-print-directory build GOOS="$${platform%/*}" GOARCH="$${platform#*/}"; \
	done

install:
	$(GO) install $(BUILD_FLAGS) ./pkg/bridge ./pkg/relay/server

test-ut:
	$(GO) test $(TEST_FLAGS) $(GO_PACKAGES)
	$(GO) vet $(GO_PACKAGES)

build-image:
	docker build -f deploy/docker/Dockerfile --target bridge -t "$(BRIDGE_IMAGE)" .
	docker build -f deploy/docker/Dockerfile --target server -t "$(SERVER_IMAGE)" .

test-it:
	bash deploy/docker/smoke.sh "$(BRIDGE_IMAGE)" "$(SERVER_IMAGE)"

clean:
	rm -rf -- ./bin
