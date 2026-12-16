# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
FROM node:26-bookworm AS airi
WORKDIR /airi
ENV CI=true HUSKY=0 SKIP_SIMPLE_GIT_HOOKS=1
RUN git clone --depth 1 --branch v0.16.1 https://github.com/moeru-ai/airi.git . \
    && test "$(git rev-parse HEAD)" = 0093971b881db638b474209951a155c530d162e6
RUN npm install -g pnpm@11.24.0
RUN --mount=type=cache,target=/root/.local/share/pnpm/store \
    ONNXRUNTIME_NODE_INSTALL_CUDA=skip npm_config_onnxruntime_node_install_cuda=skip \
    pnpm install --frozen-lockfile --fetch-timeout=240000 --fetch-retries=4
COPY airi/configure.mjs /tmp/configure.mjs
RUN --mount=type=cache,target=/airi/.cache node /tmp/configure.mjs \
    && TARGET_HUGGINGFACE_SPACE=true VITE_APP_TARGET_HUGGINGFACE_SPACE=true NODE_OPTIONS=--max-old-space-size=6144 pnpm -F @proj-airi/stage-web run build --base=/airi/stage/

FROM golang:1.27.4-alpine AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY *.go ./
COPY web/templates ./web/templates
COPY web/assets ./web/assets
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/assistant .

FROM alpine:3.23
RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates poppler-utils \
    && addgroup -g 10001 -S nexo \
    && adduser -u 10001 -S -G nexo -H -s /sbin/nologin nexo \
    && mkdir -p /data \
    && chown 10001:10001 /data
WORKDIR /app
COPY --from=backend /out/assistant /app/assistant
COPY --from=airi /airi/apps/stage-web/dist ./stage
COPY --from=airi /airi/LICENSE ./stage/AIRI-LICENSE.txt
USER 10001:10001
EXPOSE 8000
CMD ["/app/assistant"]
