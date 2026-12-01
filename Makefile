.PHONY: test vet fmt check

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

# Everything CI should run: formatting, vet, tests (tests load every example config).
check:
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)
	go vet ./...
	go test ./...
