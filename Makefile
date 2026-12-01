.PHONY: build sim scenario test vet fmt check

SPEED  ?= 60
S      ?= normal
CONFIG ?= configs/2x20.yaml

build:
	go build -o bin/tbs-sim ./cmd/tbs-sim

# Bench sim with fresh air everywhere. Ctrl-C to stop.
sim:
	go run ./cmd/tbs-sim -config $(CONFIG) -speed $(SPEED)

# A scenario from scenarios/, e.g. make scenario S=tube-blockage SPEED=600 (SPEED=0: flat out).
scenario:
	go run ./cmd/tbs-sim -scenario scenarios/$(S).yaml -speed $(SPEED)

test:
	go test ./...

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
