# bindhole — container-first build system.
#
# The host needs nothing but podman (or docker) + git + make: every target
# shells into the right OCI image via $(CONTAINER) (defaults to podman,
# overridable: `make CONTAINER=docker <target>`). The first run pulls images
# from docker.io; later runs use the podman cache plus the volumes below.
#
# Sandbox note: podman cannot run inside Claude Code's sandboxed Bash
# environment (it must write /run/user/<uid>/libpod, and /run is a read-only
# tmpfs there), so container commands run outside the sandbox via the
# permission prompt.

CONTAINER ?= podman

# With the name of the registry, as podman does not guess it on every system.
GO_IMAGE         ?= docker.io/library/golang:1.26-bookworm
NODE_IMAGE       ?= docker.io/library/node:26-bookworm-slim
SHELLCHECK_IMAGE ?= docker.io/koalaman/shellcheck:stable

# The system of the server for `make test-installer` and `make e2e`. The installer also
# supports other releases of Debian, and ubuntu, fedora, opensuse/leap and opensuse/tumbleweed.
TEST_IMAGE ?= docker.io/library/debian:bookworm
# How to start a container with systemd in it. The capability is for sudo on Fedora, which
# reads /etc/shadow. (Docker does not know --systemd, and needs other options.)
TEST_OPTIONS ?= --systemd=always --cap-add=DAC_READ_SEARCH

# Version stamped into the binary via -X main.version: that of the git tag, like v1.0.0, or
# "dev" without one (override: make build VERSION=v1.2.3).
VERSION ?= $(shell git describe --tags --match 'v[0-9]*' --dirty 2>/dev/null || echo dev)

# Host repo root, mounted read-write at /src in every container.
SRC     := $(CURDIR)
BIN_DIR := $(SRC)/bin

# Cache volumes keep repeat container runs fast.
GOCACHE_VOL := bindhole-gocache
GOMOD_VOL   := bindhole-gomod
NODEMOD_VOL := bindhole-nodemodules

# `make dev` runs two containers (engine + vite dev server) on this network.
# Their ports are published on loopback only, because the Vite dev server has
# no login and serves the source tree. Set DEV_BIND=0.0.0.0 to reach them from
# another machine.
DEV_NETWORK := bindhole-dev
DEV_ENGINE  := bindholed-dev
DEV_WEB     := bindhole-web-dev
DEV_BIND    ?= 127.0.0.1

# The containers of `make test-installer` and `make e2e`, named like their images.
TEST_CONTAINERS := bindhole-test bindhole-e2e-server bindhole-e2e-client

# :z relabels the bind mount for SELinux-enabled hosts; a no-op elsewhere.
# Keep it lowercase (shared): :Z makes the label private to one container, so
# starting a second one on the same tree locks the first out (`make dev` runs
# two, and test targets may run alongside it).
ENGINE_MOUNTS := -v "$(SRC)":/src:z \
	-v "$(GOCACHE_VOL)":/go/cache \
	-v "$(GOMOD_VOL)":/go/pkg/mod
# GOFLAGS: no commit in these binaries. To find it, Go runs Git, which refuses a checkout
# that another user owns, as in a container of root: on a CI runner with sudo, or with Docker.
ENGINE_ENV := -e CGO_ENABLED=0 -e GOCACHE=/go/cache -e GOFLAGS=-buildvcs=false
WEB_MOUNTS := -v "$(SRC)":/src:z -v "$(NODEMOD_VOL)":/src/web/node_modules

# Installs the packages of the web UI, but only if package-lock.json is not the
# one from the last time. `npm ci` begins with deleting them all, so it would also
# break a `make dev` that runs at the same time.
NPM_CI := cmp -s package-lock.json node_modules/.installed || \
	{ npm ci && cp package-lock.json node_modules/.installed; }

.PHONY: help all build assets test-engine test-web lint-shell test-installer \
	e2e dev dev-engine dev-web clean distclean

help:
	@echo "bindhole — every target runs in a container via $(CONTAINER) (override: CONTAINER=docker)"
	@echo ""
	@echo "  make build           multi-stage build, web/dist embedded -> bin/bindholed"
	@echo "  make assets          build web/dist and stage it for go:embed"
	@echo "  make test-engine     gofmt check + go vet + go test in $(GO_IMAGE)"
	@echo "  make test-web        eslint + prettier + vue-tsc + vitest in $(NODE_IMAGE)"
	@echo "  make lint-shell      shellcheck over the installer and its tests"
	@echo "  make test-installer  installs, upgrades and removes bindhole in $(TEST_IMAGE)"
	@echo "  make e2e             installs it there, and uses it from another machine"
	@echo "  make dev-engine      engine alone on :8087 (password: bindhole)"
	@echo "  make dev             engine :8087 + Vite dev server :5173"
	@echo "  make clean           remove build artifacts (bin/, web/dist, embed staging)"
	@echo "  make distclean       clean + remove cache volumes, image and dev network"

all: test-engine test-web build

# --- build -------------------------------------------------------------------

build:
	$(CONTAINER) build --build-arg VERSION="$(VERSION)" -t bindhole:latest .
	@mkdir -p "$(BIN_DIR)"
	@-$(CONTAINER) rm -f bindhole-extract >/dev/null 2>&1
	@$(CONTAINER) create --name bindhole-extract bindhole:latest >/dev/null
	@$(CONTAINER) cp bindhole-extract:/usr/local/bin/bindholed "$(BIN_DIR)/bindholed"
	@$(CONTAINER) rm bindhole-extract >/dev/null
	@echo "==> $(BIN_DIR)/bindholed"

assets:
	@echo "==> building web UI in $(NODE_IMAGE), staging dist for go:embed"
	$(CONTAINER) run --rm $(WEB_MOUNTS) -w /src/web "$(NODE_IMAGE)" \
		sh -c '$(NPM_CI) && npm run build'
	@mkdir -p engine/internal/webui/dist
	@find engine/internal/webui/dist -mindepth 1 ! -name .gitkeep -delete
	@cp -a web/dist/. engine/internal/webui/dist/

# --- verification ---------------------------------------------------------------

# -count=1 switches the cache for test results off. It does not notice changes outside of
# engine/, like in the manpage.
test-engine:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -w /src/engine "$(GO_IMAGE)" \
		sh -c 'u=$$(gofmt -l .); [ -z "$$u" ] || { echo "gofmt needed:"; echo "$$u"; exit 1; }; go vet ./... && go test -count=1 ./...'

test-web:
	$(CONTAINER) run --rm $(WEB_MOUNTS) -w /src/web "$(NODE_IMAGE)" \
		sh -c '$(NPM_CI) && npm run lint && npm run lint:format && npm run typecheck && npm run test'

lint-shell:
	$(CONTAINER) run --rm -v "$(SRC)":/src:z -w /src "$(SHELLCHECK_IMAGE)" \
		installer/install.sh installer/uninstall.sh installer/bindhole \
		installer/advanced/Scripts/* installer/advanced/bash-completion/* \
		test/run.sh test/installer/*.sh test/installer/*.bash test/installer/*.bats \
		test/e2e/*.sh test/e2e/*.bats \
		engine/internal/bind/testdata/*.sh

# The binary for the tests is not the one in bin/, as it has no web UI.
test-installer:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -w /src/engine "$(GO_IMAGE)" \
		go build -ldflags "-X main.version=v0.0.0-test" -o /src/bin/test/bindholed ./cmd/bindholed
	$(CONTAINER) build --build-arg BASE="$(TEST_IMAGE)" -t bindhole-test test/installer
	@-$(CONTAINER) rm -f bindhole-test >/dev/null 2>&1
	$(CONTAINER) run -d --rm --name bindhole-test $(TEST_OPTIONS) -v "$(SRC)":/src:ro,z bindhole-test
	@$(CONTAINER) exec bindhole-test bash /src/test/run.sh; rc=$$?; \
		$(CONTAINER) rm -f bindhole-test >/dev/null; exit $$rc

# Installs bin/bindholed like on a real server, and builds it first. So if you want to keep a
# binary with a VERSION there, set it here as well.
e2e: build
	CONTAINER="$(CONTAINER)" TEST_IMAGE="$(TEST_IMAGE)" TEST_OPTIONS="$(TEST_OPTIONS)" bash test/e2e/run-e2e.sh

# --- development ------------------------------------------------------------------

# Fails harmlessly when the network already exists.
CREATE_DEV_NETWORK = $(CONTAINER) network create "$(DEV_NETWORK)" >/dev/null 2>&1 || true

# Stop the containers by name: PID 1 in a container ignores signals it has no
# handler for, so forwarding Ctrl-C alone leaves them running after make exits.
dev:
	@echo "==> starting engine (:8087) + web dev server (:5173) on network $(DEV_NETWORK); Ctrl-C stops both"
	@$(CREATE_DEV_NETWORK)
	@trap 'kill $$engine $$web 2>/dev/null; $(CONTAINER) rm -f $(DEV_ENGINE) $(DEV_WEB) >/dev/null 2>&1; exit 130' HUP INT TERM; \
	$(MAKE) --no-print-directory dev-engine & engine=$$!; \
	$(MAKE) --no-print-directory dev-web & web=$$!; \
	rc=0; wait $$engine || rc=$$?; wait $$web || rc=$$?; exit $$rc

# The shell waits for a build in the background, as it could not react to Ctrl-C
# during one in the foreground. After exec the daemon gets the signal itself;
# `go run` would swallow it. The config files are copies because bindhole changes
# them.
dev-engine:
	@$(CREATE_DEV_NETWORK)
	@-$(CONTAINER) rm -f $(DEV_ENGINE) >/dev/null 2>&1
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) \
		--network "$(DEV_NETWORK)" --name $(DEV_ENGINE) --stop-timeout 2 \
		-p "$(DEV_BIND):8087:8087" -w /src/engine "$(GO_IMAGE)" \
		sh -c 'trap "exit 130" INT TERM; \
			install -m 600 /src/dev/bindhole.dev.toml /tmp/bindhole.conf; \
			cp /src/dev/named.conf /tmp/; touch /tmp/named.conf.bindhole; \
			go build -o /tmp/bindholed ./cmd/bindholed & wait $$! && \
			exec /tmp/bindholed --config /tmp/bindhole.conf'

dev-web:
	@$(CREATE_DEV_NETWORK)
	@-$(CONTAINER) rm -f $(DEV_WEB) >/dev/null 2>&1
	$(CONTAINER) run --rm $(WEB_MOUNTS) -e BINDHOLE_API="http://$(DEV_ENGINE):8087" \
		--network "$(DEV_NETWORK)" --name $(DEV_WEB) --stop-timeout 2 \
		-p "$(DEV_BIND):5173:5173" -w /src/web "$(NODE_IMAGE)" \
		sh -c '$(NPM_CI) && npm run dev -- --host 0.0.0.0'

# --- cleanup ------------------------------------------------------------------------

clean:
	rm -rf "$(BIN_DIR)" web/dist engine/internal/webui/dist
	@mkdir -p engine/internal/webui/dist
	@touch engine/internal/webui/dist/.gitkeep

# Containers go first: a running one keeps its volumes and the network in use.
distclean: clean
	-$(CONTAINER) rm -f $(DEV_ENGINE) $(DEV_WEB) bindhole-extract $(TEST_CONTAINERS) >/dev/null 2>&1 || true
	-$(CONTAINER) rmi bindhole:latest $(TEST_CONTAINERS) >/dev/null 2>&1 || true
	-$(CONTAINER) volume rm "$(GOCACHE_VOL)" "$(GOMOD_VOL)" "$(NODEMOD_VOL)" >/dev/null 2>&1 || true
	-$(CONTAINER) network rm "$(DEV_NETWORK)" bindhole-e2e >/dev/null 2>&1 || true
