# One Go build, two images:
#   docker build --target mini -f docker/build/Dockerfile .   # smallest: distroless, mangathr only (default)
#   docker build --target jxl  -f docker/build/Dockerfile .   # + cjxl/djxl for download.convert (opt-in)

## Build
FROM golang:1.27-alpine AS build

WORKDIR /app

# Add build dependencies
RUN apk add make

# Install go dependencies separately
# Allows for docker layer caching
COPY go.mod go.sum Makefile ./
RUN make deps

# Build the package
COPY . .
ARG VERSION COMMIT
RUN make build VERSION=${VERSION} COMMIT=${COMMIT}

## jxl: Alpine with libjxl-tools. Conversion stays off until download.convert.command is set.
FROM alpine:3.23 AS jxl

RUN apk add --no-cache libjxl-tools ca-certificates tzdata
COPY --from=build /app/bin/mangathr /mangathr

# These override download.path / database.sqlite.path in the config file.
ENV MANGATHR_CONFIG=/config/config \
    MANGATHR_DATA=/data \
    MANGATHR_DATABASE_SQLITE_PATH=/config/db.sqlite
VOLUME ["/config", "/data"]
ENTRYPOINT ["/mangathr"]

## mini (last, so it's the default target): distroless, nothing but mangathr.
FROM gcr.io/distroless/static-debian12 AS mini

COPY --from=build /app/bin/mangathr /mangathr

# These override download.path / database.sqlite.path in the config file.
ENV MANGATHR_CONFIG=/config/config \
    MANGATHR_DATA=/data \
    MANGATHR_DATABASE_SQLITE_PATH=/config/db.sqlite
VOLUME ["/config", "/data"]
ENTRYPOINT ["/mangathr"]
