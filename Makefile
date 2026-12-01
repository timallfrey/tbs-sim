.PHONY: build sim scenario server db-setup test test-db vet fmt check web web-install web-build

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

# Operator HMI: Vite dev server on :5173, proxying /api and /ws to tbs-server :8090.
web:
	cd web && npm run dev

web-install:
	cd web && npm ci

# Build web/dist; tbs-server serves it at / (its -web flag).
web-build:
	cd web && npm run build

WEB_TEST = @if [ -d web/node_modules ]; then cd web && npm run --silent typecheck && npm test --silent; else echo "web: skipped (run make web-install)"; fi

test:
	go test ./...
	$(WEB_TEST)

# Tests including the Postgres historian (needs make db-setup).
test-db:
	TBS_TEST_DATABASE_URL='$(TBS_TEST_DATABASE_URL)' go test ./...
	$(WEB_TEST)

vet:
	go vet ./...

fmt:
	gofmt -w .

# Everything CI should run: formatting, vet, Go tests (configs load,
# scenarios play, app end-to-end), web type-check and tests.
check:
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)
	go vet ./...
	go test ./...
	$(WEB_TEST)
