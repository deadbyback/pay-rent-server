DB_URL ?= postgres://payrent:payrent@localhost:5432/payrent?sslmode=disable
LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0

.PHONY: deps run migrate test lint build

deps:            ## start PostgreSQL and SeaweedFS
	docker compose up -d postgres seaweedfs

migrate:         ## apply migrations to the local database
	PAYRENT_DATABASE_URL=$(DB_URL) go run ./cmd/api migrate up

run: migrate     ## run the API on :8080
	PAYRENT_DATABASE_URL=$(DB_URL) go run ./cmd/api serve

test:            ## unit tests; set PAYRENT_TEST_DATABASE_URL for DB tests
	go test -race ./...

lint:
	$(LINT) run ./...

build:
	go build -o bin/api ./cmd/api
