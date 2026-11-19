.PHONY: dev build run test vet

# Reads templates and static files from ./web on every request, so edits show on refresh.
dev:
	go run ./cmd/orca -dev

# One static binary; templates and assets are embedded.
build:
	CGO_ENABLED=0 go build -o bin/orca ./cmd/orca

run: build
	./bin/orca

vet:
	go vet ./...

test:
	go test ./...
