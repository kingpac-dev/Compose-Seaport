# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS go-build
WORKDIR /app
COPY go.work go.work.sum* go.mod go.sum ./
COPY cmd/seaport-compose/go.mod cmd/seaport-compose/go.sum ./cmd/seaport-compose/
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/seaport-builder ./cmd/seaport-builder

FROM alpine:3.21
RUN apk add --no-cache ca-certificates docker-cli docker-cli-compose docker-cli-buildx git curl
COPY --from=go-build /out/seaport-builder /usr/local/bin/seaport-builder
ENTRYPOINT ["/usr/local/bin/seaport-builder"]
