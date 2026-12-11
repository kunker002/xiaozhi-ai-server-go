GO_TAGS ?= nolibopusfile

.PHONY: all web build run test dev-web clean

all: web build

web:
	cd web && npm ci && npm run build

build:
	go build -tags $(GO_TAGS) -o bin/xiaozhi-server ./cmd/xiaozhi-server

run: build
	./bin/xiaozhi-server -config config.yaml

test:
	go test -tags $(GO_TAGS) ./...

dev-web:
	cd web && npm run dev

clean:
	rm -rf bin web/dist/assets web/dist/index.html
