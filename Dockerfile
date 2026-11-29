# syntax=docker/dockerfile:1

# Базовые образы закреплены по дайджесту (индекс для всех архитектур):
# тег и дайджест меняются вместе.
ARG NODE_IMAGE=node:22.23.4-bookworm-slim@sha256:5ec23b7c622b00547753bc6ffd78085dd868a68aeb41c8e0a1418f033e13d96d
ARG GO_IMAGE=golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34
ARG ALPINE_IMAGE=alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
ARG GOVULNCHECK_VERSION=v1.9.0

FROM ${NODE_IMAGE} AS web-deps
WORKDIR /src/web
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN --mount=type=cache,target=/root/.npm npm ci --ignore-scripts

FROM web-deps AS npm-audit
RUN npm audit --audit-level=high && touch /tmp/npm-audit.ok

FROM web-deps AS web
COPY api/openapi.yaml /src/api/openapi.yaml
COPY web/ ./
RUN set -eu; \
    npx openapi-typescript ../api/openapi.yaml -o /tmp/schema.d.ts; \
    if ! cmp -s /tmp/schema.d.ts src/api/schema.d.ts; then echo "web/src/api/schema.d.ts is out of date: run npm run gen:api"; exit 1; fi; \
    npm run typecheck; \
    npm run lint; \
    npm test; \
    npm run build

FROM ${GO_IMAGE} AS base
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .

FROM base AS audit
ARG GOVULNCHECK_VERSION
COPY --from=npm-audit /tmp/npm-audit.ok /tmp/npm-audit.ok
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    go run "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}" ./...; \
    go run "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}" -tags postgres ./...

FROM base AS check
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    unformatted="$(gofmt -l .)"; \
    if [ -n "$unformatted" ]; then echo "gofmt: $unformatted"; exit 1; fi; \
    go vet ./...; \
    go vet -tags postgres ./...; \
    go vet -tags integration ./...; \
    go vet -tags postgres,integration ./...; \
    go build -tags postgres ./...; \
    go test -count=1 -race ./...; \
    go test -count=1 -race -tags postgres ./cmd/transitlab-api/...; \
    go run ./tools/releasecheck -git=false .

FROM base AS build
ENV CGO_ENABLED=0
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w" -tags postgres -o /out/ \
      ./cmd/transitlab-api \
      ./cmd/transitlab-migrate \
      ./cmd/transitlab-ingest \
      ./cmd/transitlab-eval \
      ./cmd/transitlab-plan \
      ./cmd/transitlab-sim \
      ./cmd/transitlab-qa \
      ./internal/e2e/cmd/transitlab-e2e

FROM base AS dist-build
ENV CGO_ENABLED=0
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    for target in linux/amd64 linux/arm64 darwin/arm64 windows/amd64; do \
      os="${target%/*}"; arch="${target#*/}"; ext=""; \
      if [ "$os" = windows ]; then ext=".exe"; fi; \
      dir="/dist/transitlab_${os}_${arch}"; \
      for cmd in transitlab-api transitlab-migrate transitlab-ingest transitlab-eval transitlab-plan transitlab-sim transitlab-qa; do \
        GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags="-s -w" -tags postgres -o "$dir/$cmd$ext" "./cmd/$cmd"; \
      done; \
      tar -czf "$dir.tar.gz" -C "$dir" .; \
    done

FROM scratch AS dist
COPY --from=dist-build /dist/*.tar.gz /

FROM ${ALPINE_IMAGE} AS runtime
RUN addgroup -S transitlab \
 && adduser -S -G transitlab -h /home/transitlab transitlab \
 && mkdir -p /work \
 && chown transitlab:transitlab /work
COPY --from=build /out/ /usr/local/bin/
COPY --from=web /src/web/dist/ /usr/share/transitlab/web/
ENV TRANSITLAB_WEB_DIR=/usr/share/transitlab/web
USER transitlab
WORKDIR /work
EXPOSE 8080
CMD ["transitlab-api", "-listen", "0.0.0.0:8080"]
