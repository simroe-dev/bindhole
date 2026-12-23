# syntax=docker/dockerfile:1
#
# Use `make build`, which also copies the binary to bin/bindholed. To set its version:
# make build VERSION=v0.1.0

FROM docker.io/library/node:26-bookworm-slim AS web
WORKDIR /web
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM docker.io/library/golang:1.26-bookworm AS engine
ARG VERSION=dev
WORKDIR /src
COPY engine/go.mod engine/go.sum engine/
RUN cd engine && go mod download
COPY engine/ engine/
# go:embed cannot reach outside its package, so stage dist there (as `make assets` does).
COPY --from=web /web/dist ./engine/internal/webui/dist
WORKDIR /src/engine
RUN CGO_ENABLED=0 go build -trimpath \
	-ldflags "-s -w -X main.version=${VERSION}" \
	-o /usr/local/bin/bindholed ./cmd/bindholed

FROM docker.io/library/debian:bookworm-slim
COPY --from=engine /usr/local/bin/bindholed /usr/local/bin/bindholed
EXPOSE 8080 8443
ENTRYPOINT ["/usr/local/bin/bindholed"]
