BINARY := bin/3x-ui-portal

.PHONY: all web build test clean docker dev

all: web build

web:
	cd web && npm ci && npm run build

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BINARY) ./cmd/server

test:
	go test -race -v ./...

docker:
	docker build -t 3x-ui-portal:local .

clean:
	rm -rf bin/ internal/webui/dist/assets internal/webui/dist/index.html

dev:
	go run ./cmd/server
