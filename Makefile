.DEFAULT_GOAL := help
.PHONY: help build test lint

help: ## List available targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "%-12s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build every package
	go build ./...

test: ## Run the full test suite
	go test ./...

lint: ## Format check and vet, the same commands CI runs
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "$$out"; exit 1; fi
	go vet ./...
