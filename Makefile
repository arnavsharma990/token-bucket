.PHONY: all fmt fmt-check vet lint test race fuzz bench cover build run docker clean

all: fmt vet test

fmt:
	gofmt -w .

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "unformatted files:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...

lint: vet fmt-check
	node --check web/app.js

test:
	go test ./...

race:
	go test -race ./...

fuzz:
	go test -fuzz=FuzzConsume -fuzztime=10s .
	go test -fuzz=FuzzMemoryStore -fuzztime=10s .
	go test -fuzz=FuzzLimiterMemory -fuzztime=10s .

bench:
	go test -run '^$$' -bench . -benchmem .

cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out

build:
	mkdir -p bin
	go build -trimpath -o bin/ratelimitd ./cmd/ratelimitd
	go build -trimpath -o bin/tbctl ./cmd/tbctl

run:
	go run ./cmd/ratelimitd -addr :8080

docker:
	docker build -t ratelimit:dev .

clean:
	rm -rf bin coverage.out
