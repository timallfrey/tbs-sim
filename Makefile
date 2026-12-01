.PHONY: build sim scenario server db-setup test test-db vet fmt check

SPEED  ?= 60
S      ?= normal
CONFIG ?= configs/2x20.yaml
DATABASE_URL          ?= postgres:///tbs?host=/var/run/postgresql
TBS_TEST_DATABASE_URL ?= postgres:///tbs_test?host=/var/run/postgresql

build:
	go build -o bin/ ./cmd/...

# Bench sim with fresh air everywhere; tag server on :8091 for tbs-server. Ctrl-C to stop.
sim:
	go run ./cmd/tbs-sim -config $(CONFIG) -speed $(SPEED)

# A scenario from scenarios/, e.g. make scenario S=tube-blockage SPEED=600 (SPEED=0: flat out).
scenario:
	go run ./cmd/tbs-sim -scenario scenarios/$(S).yaml -speed $(SPEED)

# Supervisory backend on :8090, following the sim on :8091. DB=memory to run without Postgres.
server:
	go run ./cmd/tbs-server -config $(CONFIG) -db $(or $(DB),$(DATABASE_URL))

# One-time local Postgres/TimescaleDB setup (asks for sudo).
db-setup:
	scripts/db-setup.sh

test:
	go test ./...

# Tests including the Postgres historian (needs make db-setup).
test-db:
	TBS_TEST_DATABASE_URL='$(TBS_TEST_DATABASE_URL)' go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

# Everything CI should run: formatting, vet, tests (tests load every example
# config and play every M1 scenario).
check:
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)
	go vet ./...
	go test ./...
