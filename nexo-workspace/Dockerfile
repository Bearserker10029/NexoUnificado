# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
# SPDX-License-Identifier: Apache-2.0
#
# Binario estatico (CGO_ENABLED=0): la imagen final no lleva toolchain Go ni
# shell, solo el binario y los certificados de CA.
FROM golang:1.27.4-alpine AS build
WORKDIR /src
# El shell no tiene dependencias externas: solo biblioteca estandar.
COPY go.mod ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY *.go ./
COPY templates/ templates/
COPY static/ static/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/nexo-workspace .

FROM alpine:3.23
RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates \
    && addgroup -g 10001 -S nexo \
    && adduser -u 10001 -S -G nexo -H -s /sbin/nologin nexo \
    && mkdir -p /data \
    && chown 10001:10001 /data
WORKDIR /app
COPY --from=build /out/nexo-workspace /app/nexo-workspace
COPY --chown=10001:10001 apps.json /app/apps.default.json
USER 10001:10001
EXPOSE 8080
CMD ["/app/nexo-workspace"]
