.PHONY: migrate-up migration-down setup-local

setup-local:
	@./scripts/setup-local.sh

migrate-up:
	@go run ./cmd/migrate up

migrate-down:
	@go run ./cmd/migrate down

run:
	@go run ./cmd/api

# Production builds
build:
	mkdir -p build
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o build/api ./cmd/api
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o build/worker ./cmd/worker

build-api:
	mkdir -p build
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o build/api ./cmd/api

build-worker:
	mkdir -p build
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o build/worker ./cmd/worker

# Production start commands
start: build-api
	./build/api

start-worker: build-worker
	./build/worker

# Cleanup
clean:
	rm -rf build
