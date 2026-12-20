.DEFAULT_GOAL := help
.PHONY: help build test lint

help: ## List available targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "%-12s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the library and the binary
	go build ./...
	cd cmd/muster && go build -o ../../muster .

test: ## Run the full test suite, library and binary
	go test -race ./...
	cd cmd/muster && go test -race ./...

lint: ## Format check and vet, the same commands CI runs
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "$$out"; exit 1; fi
	go vet ./...
	cd cmd/muster && go vet ./...
