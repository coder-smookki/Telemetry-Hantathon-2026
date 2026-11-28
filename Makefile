.PHONY: setup fmt-check vet test build release-check

setup:
	go mod download

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt -l:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...

test:
	go test ./...

build:
	go build -o bin/ ./cmd/...

release-check:
	go run ./tools/releasecheck .
