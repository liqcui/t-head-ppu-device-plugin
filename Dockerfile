ARG GO_VERSION=1.24
FROM golang:${GO_VERSION} AS build

WORKDIR /src
COPY . .
RUN go mod tidy
ARG VERSION=v0.1.0
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/ppu-device-plugin ./cmd/ppu-device-plugin

FROM ubuntu:24.04
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/ppu-device-plugin /usr/bin/ppu-device-plugin
ENTRYPOINT ["/usr/bin/ppu-device-plugin"]
