.PHONY: web check run
web:
	cd web && npm ci && npm run build
check: web
	test -z "$$(gofmt -l cmd internal)"
	go vet ./cmd/... ./internal/...
	go test ./cmd/... ./internal/...
run: web
	go run ./cmd/server
