# Common tasks. Requires Go 1.23+, bun 1.2+ for the web app, and Postgres 16 (or docker compose).
E2E_DATABASE_URL ?= postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable

.PHONY: fixtures build test api worker probe up down fmt vet web-install web-dev web-build web-test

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

web-install:      ## install web dependencies
	cd web && bun install

web-dev:          ## Vite dev server on :5173, proxying /v1 to the API on :8080
	cd web && bun run dev

web-build:        ## typecheck and build the web app into web/dist
	cd web && bun run build

web-test:         ## UI end-to-end tests (jsdom) over recorded real API output
	cd web && bun run test

fixtures:         ## regenerate the UI test fixtures from the Go server (needs Postgres)
	DUMP_FIXTURES=../web/src/fixtures E2E_DATABASE_URL='$(E2E_DATABASE_URL)' go test ./e2e -run TestDumpFixtures -count=1
