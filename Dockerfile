# syntax=docker/dockerfile:1
#
# bindhole production build — multi-stage:
#   1. web:     build the Vue UI
#   2. engine:  go build with web/dist embedded via go:embed
#   3. runtime: minimal image carrying the single bindholed binary
#
# The usual entry point is `make build` (podman), which also extracts the
# binary to bin/bindholed. Version stamping: make build VERSION=v0.1.0

# ---- Stage 1: web UI ---------------------------------------------------------
FROM docker.io/library/node:26-bookworm-slim AS web
WORKDIR /web
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN npm ci
COPY web/ ./
RUN npm run build

# ---- Stage 2: engine -----------------------------------------------------------
FROM docker.io/library/golang:1.26-bookworm AS engine
ARG VERSION=dev
WORKDIR /src
COPY engine/go.mod engine/go.sum engine/
RUN cd engine && go mod download
COPY engine/ engine/
# go:embed cannot reach outside its package directory — stage dist in.
# (`make assets` does the same thing for local builds.)
COPY --from=web /web/dist ./engine/internal/webui/dist
WORKDIR /src/engine
RUN CGO_ENABLED=0 go build -trimpath \
	-ldflags "-s -w -X main.version=${VERSION}" \
	-o /usr/local/bin/bindholed ./cmd/bindholed

# ---- Stage 3: runtime -----------------------------------------------------------
FROM docker.io/library/debian:bookworm-slim
COPY --from=engine /usr/local/bin/bindholed /usr/local/bin/bindholed
EXPOSE 8087
ENTRYPOINT ["/usr/local/bin/bindholed"]
