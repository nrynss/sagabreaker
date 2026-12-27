# syntax=docker/dockerfile:1
# Sagabreaker image (T6.3): Vite build -> embedded Go binary -> alpine runtime.
# Base images are pinned by digest (multi-arch manifest digests).

FROM node:22-alpine@sha256:2dcba0c1231f6aeb65339ab6c76a46f4c1e5f697de5a48243abdcbf50edbc498 AS web
WORKDIR /src
COPY web/package.json web/package-lock.json ./web/
RUN cd web && npm ci --no-audit --no-fund
COPY web ./web
COPY corpus ./corpus
COPY testdata/stories ./testdata/stories
COPY testdata/tokens ./testdata/tokens
# `npm run build` = svelte-check + vite build -> web/dist. vite.config.ts
# reads ../corpus/manifest.json and ../testdata/stories/*.txt (verified
# SHA-256), so those directories must sit beside web/ as they do in the repo.
# Optional: usage events (PostHog). Both values are public and end up in the
# page; without a token the build sends nothing.
ARG VITE_PUBLIC_POSTHOG_PROJECT_TOKEN=
ARG VITE_PUBLIC_POSTHOG_HOST=
RUN cd web && \
    VITE_PUBLIC_POSTHOG_PROJECT_TOKEN="$VITE_PUBLIC_POSTHOG_PROJECT_TOKEN" \
    VITE_PUBLIC_POSTHOG_HOST="$VITE_PUBLIC_POSTHOG_HOST" \
    npm run build

FROM golang:1.27-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY prompts ./prompts
COPY corpus ./corpus
COPY scripts ./scripts
COPY tests ./tests
# Replace the committed placeholder UI (internal/app/dist/index.html)
# with the real Vite output, then embed it into the binary
# (//go:embed all:dist in internal/app/static.go). modernc SQLite is
# pure Go, so CGO_ENABLED=0 gives a fully static binary.
RUN rm -rf ./internal/app/dist
COPY --from=web /src/web/dist/ ./internal/app/dist/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/sagabreaker ./cmd/sagabreaker \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/sagabreaker-corpus ./scripts/corpus

FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
# ca-certificates: the binary calls https://api.subq.ai when live
# features are enabled. wget (busybox) backs the HEALTHCHECK.
RUN apk add --no-cache ca-certificates \
 && addgroup -S sagabreaker \
 && adduser -S -G sagabreaker -u 10001 sagabreaker \
 && mkdir -p /data \
 && chown sagabreaker:sagabreaker /data \
 && chmod 0700 /data
COPY --from=build /out/sagabreaker /usr/local/bin/sagabreaker
COPY --from=build /out/sagabreaker-corpus /usr/local/bin/sagabreaker-corpus
# Public-edition sources for the in-image corpus command
# (docker compose --profile corpus run --rm corpus ...). These are
# the already-public fixture/public-domain texts; no private data.
COPY corpus/manifest.json /opt/corpus-root/corpus/manifest.json
COPY testdata/stories /opt/corpus-root/testdata/stories
ENV SAGABREAKER_ADDR=0.0.0.0:8080 \
    SAGABREAKER_DATA_DIR=/data
USER sagabreaker
VOLUME ["/data"]
EXPOSE 8080
# Assumes the in-image address above; overriding SAGABREAKER_ADDR to a
# different port requires a matching healthcheck override (compose).
# /readyz (not /healthz) so a draining instance turns unhealthy.
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/readyz || exit 1
ENTRYPOINT ["/usr/local/bin/sagabreaker"]
