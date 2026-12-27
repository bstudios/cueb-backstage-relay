VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test e2e soak fuzz dist clean

build:
	go build -ldflags "$(LDFLAGS)" -o backstage-relay .

test:
	go vet ./...
	go test -race -count=1 ./...

# Browser test against the real binary (needs Node and Playwright).
e2e: build
	node e2e/run.js

# Long-running leak check, e.g. make soak SOAK=30m
SOAK ?= 5m
soak:
	RELAY_SOAK=$(SOAK) go test -count=1 -timeout 0 -run TestSoak -v .

fuzz:
	go test -run xxx -fuzz FuzzParseOSC -fuzztime 60s .

dist:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/backstage-relay-darwin-amd64 .
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o dist/backstage-relay-darwin-arm64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/backstage-relay-linux-amd64 .

clean:
	rm -rf dist backstage-relay
