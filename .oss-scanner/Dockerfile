# OSS Scanner Dockerfile for Movistar / O2 Cloud WebDAV Proxy.
# The scanner builds this image with network access enabled, then analyzes /src without Internet.
FROM golang:1.27.5-alpine3.25

RUN apk upgrade --no-cache && \
    apk add --no-cache ca-certificates git gcc musl-dev bash curl python3

# Scanner contract: the repository checkout lives at /src.
COPY . /src
WORKDIR /src

# Download all Go module dependencies while network access is available.
RUN go mod download && go mod verify

# Build the server binary (preserving debug symbols for analysis).
RUN mkdir -p /src/bin && \
    CGO_ENABLED=0 GOOS=linux go build -o /src/bin/movistar-proxy ./cmd/server

# Verify compilation of all packages and run cheap unit tests without failing the image build.
RUN go vet ./cmd/... ./internal/... || true
RUN (go test -count=1 ./internal/auth/... ./internal/cache/... ./internal/config/... ./internal/notifier/... ./internal/updater/... ./internal/webclient/... ./cmd/... || echo "WARNING: some tests reported failures")
