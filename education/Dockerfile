# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY static/ static/
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/nexo-education .

FROM alpine:3.23
RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 -S nexo \
    && adduser -u 10001 -S -G nexo -H -s /sbin/nologin nexo \
    && mkdir -p /data && chown 10001:10001 /data
WORKDIR /app
COPY --from=build /out/nexo-education /app/nexo-education
USER 10001:10001
EXPOSE 8080
CMD ["/app/nexo-education"]
