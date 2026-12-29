.PHONY: build licenses clean test test-race test-cover test-verbose bench run fmt vet lint help \
	docker docker-run docker-stop docker-logs \
	up down restart logs \
	up-cluster down-cluster restart-cluster logs-cluster clean-cluster-data verify-cluster

BINARY_NAME=oba
BUILD_DIR=bin
CMD_DIR=cmd/oba
DOCKER_IMAGE=oba:latest
GOLANGCI_LINT=github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
GOOS=$(shell go env GOOS)
GOARCH=$(shell go env GOARCH)
VERSION=$(shell git describe --tags --always --dirty 2>/dev/null || echo "1.0.0")
COMMIT=$(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_DATE=$(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS=-s -w -X 'main.version=$(VERSION)' -X 'main.commit=$(COMMIT)' -X 'main.buildDate=$(BUILD_DATE)'

build:
	@mkdir -p $(BUILD_DIR)
	go build -ldflags "$(LDFLAGS)" -o $(BUILD_DIR)/$(BINARY_NAME)_$(GOOS)_$(GOARCH) ./$(CMD_DIR)

# Writes the license texts of everything the released binaries contain: Go, the Unicode
# data and every module, over all platforms of .goreleaser.yml. Fails when a component
# has no license file. Homebrew keeps the license of Go one directory above GOROOT.
licenses:
	@mkdir -p $(BUILD_DIR)
	@set -e; export LC_ALL=C; out=$(BUILD_DIR)/THIRD_PARTY_LICENSES.txt; \
	goroot=$$(go env GOROOT); [ -f "$$goroot/LICENSE" ] || goroot=$$goroot/..; \
	mods=$$(for t in windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
		GOOS=$${t%/*} GOARCH=$${t#*/} go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}' ./$(CMD_DIR) || exit 1; \
	done); \
	unicode=$$(sed -n 's/^\/\/ \(Unicode [0-9.]*\) data.*/\1/p' internal/textprep/tables.go); \
	[ -n "$$unicode" ] || { echo "No Unicode version in internal/textprep/tables.go" >&2; exit 1; }; \
	{ echo "Go standard library $$(go env GOVERSION)|$$goroot"; echo "$$unicode character data|internal/textprep"; \
		echo "$$mods" | sort -u; } | \
	while IFS='|' read -r name dir; do \
		[ -n "$$name" ] || continue; \
		files=$$(find "$$dir" -maxdepth 1 -type f \( -iname 'LICEN[CS]E*' -o -iname 'COPYING*' -o -iname 'NOTICE*' \) | sort); \
		[ -n "$$files" ] || { echo "No license file found: $$name" >&2; exit 1; }; \
		printf '%s\n%s\n%s\n\n' "================================================================" "$$name" "================================================================"; \
		echo "$$files" | while read -r f; do cat "$$f"; echo; done; \
	done > $$out.tmp; \
	mv $$out.tmp $$out; \
	echo "License texts written: $$out"

clean:
	rm -rf $(BUILD_DIR)
	go clean

test:
	go test ./...

test-race:
	go test -race -timeout 30m ./...

test-cover:
	go test -cover ./...

test-verbose:
	go test -v ./...

bench:
	go test -bench=. -benchmem ./...

run: build
	./$(BUILD_DIR)/$(BINARY_NAME)_$(GOOS)_$(GOARCH) serve

fmt:
	go fmt ./...

vet:
	go vet ./...

lint: fmt vet
	go run $(GOLANGCI_LINT) run ./...

docker:
	docker build \
		--build-arg VERSION=$(VERSION) \
		--build-arg COMMIT=$(COMMIT) \
		--build-arg BUILD_DATE=$(BUILD_DATE) \
		-t $(DOCKER_IMAGE) .

docker-run:
	VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_DATE=$(BUILD_DATE) docker compose up -d --build oba

docker-stop:
	docker compose rm --stop --force oba

docker-logs:
	docker compose logs -f oba

up:
	VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_DATE=$(BUILD_DATE) docker compose up -d --build

down:
	docker compose down

restart:
	docker compose restart

logs:
	docker compose logs -f oba

up-cluster:
	VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_DATE=$(BUILD_DATE) docker compose -f docker-compose.cluster.yml up -d --build

down-cluster:
	docker compose -f docker-compose.cluster.yml down

restart-cluster:
	docker compose -f docker-compose.cluster.yml restart

logs-cluster:
	docker compose -f docker-compose.cluster.yml logs -f

clean-cluster-data:
	for node in 1 2 3; do \
		(cd docker-cluster/node$$node && rm -rf data log raft oba.pid) || exit 1; \
	done

verify-cluster:
	scripts/verify_cluster.sh

help:
	@echo "Available targets:"
	@echo "  build        - Build the binary to bin/"
	@echo "  licenses     - Write the license texts for a release to bin/ (not in build.bat)"
	@echo "  clean        - Remove build artifacts"
	@echo "  test         - Run all tests"
	@echo "  test-race    - Run tests with race detector"
	@echo "  test-cover   - Run tests with coverage"
	@echo "  test-verbose - Run tests with verbose output"
	@echo "  bench        - Run benchmarks"
	@echo "  run          - Build and run the server"
	@echo "  fmt          - Format code"
	@echo "  vet          - Run go vet"
	@echo "  lint         - Run fmt, vet and golangci-lint"
	@echo "  docker       - Build Docker image"
	@echo "  docker-run   - Build and start only the server, without the web panel"
	@echo "  docker-stop  - Stop only the server"
	@echo "  docker-logs  - View server logs"
	@echo "  up           - Build and start all services (docker compose)"
	@echo "  down         - Stop all services (docker compose)"
	@echo "  restart      - Restart all services (docker compose)"
	@echo "  logs         - View server logs (docker compose)"
	@echo "  up-cluster   - Build and start cluster services"
	@echo "  down-cluster - Stop cluster services"
	@echo "  restart-cluster - Restart cluster services"
	@echo "  logs-cluster - View cluster service logs"
	@echo "  clean-cluster-data - Remove the data and logs of the stopped cluster, keep its certificates"
	@echo "  verify-cluster - Check the running cluster, also with killed servers and a cut network"
