.PHONY: dev build run test vet

# Reads templates and static files from ./web on every request, so edits show on refresh.
dev:
	go run ./cmd/orca -dev

# Static binaries; templates and assets are embedded in bin/orca.
build:
	CGO_ENABLED=0 go build -o bin/ ./cmd/orca ./cmd/orca-import

run: build
	./bin/orca

vet:
	go vet ./...

test:
	go test ./...
