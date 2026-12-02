# Common tasks. Requires Go 1.23+ and Postgres 16 (or docker compose).
E2E_DATABASE_URL ?= postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable

.PHONY: build test api worker probe up down fmt vet

build:            ## compile all binaries into ./bin
	go build -o bin/ ./cmd/...

test:             ## end-to-end test (needs a running Postgres, see E2E_DATABASE_URL)
	E2E_DATABASE_URL='$(E2E_DATABASE_URL)' go test ./e2e/ -count=1 -v

api:              ## run the HTTP API (reads .env)
	go run ./cmd/api

worker:           ## run the watchtower and job worker (reads .env)
	go run ./cmd/worker

probe:            ## verify CoinGecko endpoints against your key; writes docs/coingecko-probe.md
	go run ./cmd/probe

up:               ## postgres + api + worker in docker
	docker compose up --build -d

down:
	docker compose down

fmt:
	gofmt -w cmd internal e2e

vet:
	go vet ./...
