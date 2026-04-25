.PHONY: help gen lint vet test build run clean tidy install-tools

GO ?= go
OAPI_CODEGEN ?= $(shell command -v oapi-codegen 2>/dev/null || echo $(HOME)/go/bin/oapi-codegen)
BIN_DIR := bin
PKG := ./...

help:
	@echo "Targets:"
	@echo "  make install-tools   - install oapi-codegen"
	@echo "  make gen             - regenerate OpenAPI server stubs"
	@echo "  make tidy            - go mod tidy"
	@echo "  make vet             - go vet"
	@echo "  make lint            - go vet (extend with golangci-lint if available)"
	@echo "  make test            - go test"
	@echo "  make build           - build cmd/api into bin/api"
	@echo "  make run             - run cmd/api"

install-tools:
	$(GO) install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.4.1

gen:
	$(OAPI_CODEGEN) -config tools/oapi-codegen.yaml api/openapi.yaml

tidy:
	$(GO) mod tidy

vet:
	$(GO) vet $(PKG)

lint: vet
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; fi

test:
	$(GO) test -race -count=1 $(PKG)

build:
	mkdir -p $(BIN_DIR)
	$(GO) build -o $(BIN_DIR)/api ./cmd/api

run:
	$(GO) run ./cmd/api

clean:
	rm -rf $(BIN_DIR)
