.PHONY: build sim scenario server db-setup db-reset test test-db vet fmt check web web-install web-build dev-key pack eng eng-web eng-build

SPEED  ?= 60
S      ?= normal
CONFIG ?= configs/2x20.yaml
DATABASE_URL          ?= postgres:///tbs?host=/var/run/postgresql
TBS_TEST_DATABASE_URL ?= postgres:///tbs_test?host=/var/run/postgresql

build:
	go build -o bin/ ./cmd/...

# Bench sim with fresh air everywhere; tag server on :8091 for tbs-server. Ctrl-C to stop.
sim:
	go run ./cmd/tbs-sim -config $(CONFIG) -speed $(SPEED) $(if $(DURATION),-duration $(DURATION))

# A scenario from scenarios/, e.g. make scenario S=tube-blockage SPEED=600 (SPEED=0: flat out).
# DURATION=24h runs past the scenario's own length (gases hold their final values).
# CONFIG=… on the command line runs it on another example config.
scenario:
	go run ./cmd/tbs-sim -scenario scenarios/$(S).yaml -speed $(SPEED) $(if $(DURATION),-duration $(DURATION)) $(if $(filter command line,$(origin CONFIG)),-config $(CONFIG))

# Supervisory backend on :8090, following the sim on :8091. DB=memory to run without Postgres.
# Engineering config comes only from signed packages (PLAN.md §15): this
# packs CONFIG with the dev key, and the server installs it only if no
# package is active yet (always, with DB=memory). After that, install new
# packages from the HMI's Configuration tab.
# Bench sign-on: admin / $(TBS_ADMIN_PIN) on every start (PoC only).
TBS_ADMIN_PIN ?= 640281
server: dev-key
	@mkdir -p bin
	go run ./cmd/tbs-eng pack -key "$(DEV_KEY)" -config $(CONFIG) -out bin/bench.tbspkg -note "make server bootstrap"
	TBS_ADMIN_PIN=$(TBS_ADMIN_PIN) go run ./cmd/tbs-server -bootstrap bin/bench.tbspkg -db $(or $(DB),$(DATABASE_URL))

# This machine's dev signing key (once): ~/.config/tbs-eng/dev-signing.key,
# public key into keys/ so the bench server trusts it (PLAN.md §15).
DEV_KEY := $(HOME)/.config/tbs-eng/dev-signing.key
dev-key:
	@if [ -f "$(DEV_KEY)" ]; then echo "dev key exists: $(DEV_KEY)"; else go run ./cmd/tbs-eng keygen -key "$(DEV_KEY)" -out-pub keys; fi

# Sign a config package from CONFIG with the dev key: make pack CONFIG=configs/4x10.yaml OUT=4x10.tbspkg
pack: dev-key
	go run ./cmd/tbs-eng pack -key "$(DEV_KEY)" -config $(CONFIG) -out $(or $(OUT),$(basename $(notdir $(CONFIG))).tbspkg)

# Norditech Engineering Tool (internal; never shipped): http://127.0.0.1:8092.
# Builds its UI first; specs in specs/, packages signed with the dev key.
eng: dev-key eng-build
	go run ./cmd/tbs-eng serve -key "$(DEV_KEY)"

# Engineering Tool UI dev server on :5174, proxying /api to tbs-eng serve on :8092.
eng-web:
	cd web && npm run dev:eng

eng-build:
	cd web && npm run --silent build:eng

# One-time local Postgres/TimescaleDB setup (asks for sudo).
db-setup:
	scripts/db-setup.sh

# Clear the bench history (readings, alarms, events, commands, audit,
# calibrations). Users are kept. Asks first.
HISTORY_TABLES = readings, point_values, tube_samples, events, alarm_log, alarms_current, commands, audit_log, calibrations, app_status, config_packages, op_settings, op_requests, lab_results, samples
db-reset:
	@echo "This deletes all history in $(or $(DB),$(DATABASE_URL)):"
	@echo "  $(HISTORY_TABLES)"
	@echo "Installed config packages go too, so the next make server installs CONFIG again."
	@echo "Users and logins are kept. Stop tbs-server first: it holds current alarms in memory and would write them back."
	@printf "Type yes to continue: "; read a; [ "$$a" = yes ] || { echo "Nothing deleted."; exit 1; }
	@# Only the tables that exist: a database last used by an older server lacks the newer ones.
	psql '$(or $(DB),$(DATABASE_URL))' -v ON_ERROR_STOP=1 -c "DO \$$\$$ DECLARE t text; BEGIN SELECT string_agg(x, ', ') INTO t FROM unnest(string_to_array('$(HISTORY_TABLES)', ', ')) AS x WHERE to_regclass(x) IS NOT NULL; IF t IS NOT NULL THEN EXECUTE 'TRUNCATE ' || t; RAISE NOTICE 'cleared: %', t; END IF; END \$$\$$;"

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
