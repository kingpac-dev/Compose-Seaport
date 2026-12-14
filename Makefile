.PHONY: web test test-security build-linux clean

web:
	cd web && npm install && npm run build

test:
	go test -race ./...
	cd cmd/seaport-compose && go test -race ./...

test-security:
	go test -v ./tests/security/...

build-linux: web
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dist/seaport-linux-amd64 ./cmd/seaport
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dist/seaport-agent-linux-amd64 ./cmd/seaport-agent
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dist/seaport-builder-linux-amd64 ./cmd/seaport-builder
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dist/seaport-upgrader-linux-amd64 ./cmd/seaport-upgrader
	cd cmd/seaport-compose && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o ../../dist/seaport-compose-linux-amd64 .

clean:
	rm -rf dist
