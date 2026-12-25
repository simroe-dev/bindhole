# Builds and tests run in containers: the host needs only podman (or docker), git and make.
# For docker: make CONTAINER=docker <target>

CONTAINER ?= podman

# With the name of the registry, as podman does not guess it on every system.
GO_IMAGE         ?= docker.io/library/golang:1.26-bookworm
NODE_IMAGE       ?= docker.io/library/node:26-bookworm-slim
SHELLCHECK_IMAGE ?= docker.io/koalaman/shellcheck:stable

# `make build` fetches the newest base images, as old ones have known flaws. Without a
# network: make build PULL=
PULL ?= --pull

# The system of the server for `make test-installer` and `make e2e`. The installer also
# supports ubuntu, fedora, opensuse/leap and opensuse/tumbleweed.
TEST_IMAGE ?= docker.io/library/debian:trixie
# For systemd in the container. Like on a server, it has SYS_ADMIN, which it needs for the
# sandbox of a service with a user of its own. DAC_READ_SEARCH is for sudo on Fedora, which
# reads /etc/shadow, and NET_ADMIN for a client in another network. With SYS_ADMIN, systemd
# mounts things as it starts, and dies if AppArmor forbids that, as on Ubuntu for podman as
# root. Docker does not know --systemd and needs other options.
TEST_OPTIONS ?= --systemd=always --cap-add=DAC_READ_SEARCH --cap-add=SYS_ADMIN --cap-add=NET_ADMIN \
	--security-opt=apparmor=unconfined

# The release that `make test-upgrade` starts with.
UPGRADE_FROM ?= v1.4.0
FUZZ_TIME ?= 30s
GOVULNCHECK ?= v1.11.0
STATICCHECK ?= v0.8.2

# The version that bindholed reports. To set it: make build VERSION=v1.2.3
VERSION ?= $(shell git describe --tags --match 'v[0-9]*' --dirty 2>/dev/null || echo dev)

SRC     := $(CURDIR)
BIN_DIR := $(SRC)/bin

# Cache volumes keep repeat container runs fast.
GOCACHE_VOL := bindhole-gocache
GOMOD_VOL   := bindhole-gomod
NODEMOD_VOL := bindhole-nodemodules

# The ports of `make dev` are on loopback only, as the Vite dev server has no login and
# serves the source tree. To reach them from another machine: DEV_BIND=0.0.0.0
DEV_NETWORK := bindhole-dev
DEV_ENGINE  := bindholed-dev
DEV_WEB     := bindhole-web-dev
DEV_BIND    ?= 127.0.0.1

# The containers of `make test-installer` and `make e2e`, named like their images.
TEST_CONTAINERS := bindhole-test bindhole-e2e-server bindhole-e2e-client \
	bindhole-ns1 bindhole-ns2 bindhole-ns3

# :z makes the mount usable under SELinux. Not :Z, which is private to one container: a
# second one on this tree, as in `make dev` or beside a test, would lock out the first.
ENGINE_MOUNTS := -v "$(SRC)":/src:z \
	-v "$(GOCACHE_VOL)":/go/cache \
	-v "$(GOMOD_VOL)":/go/pkg/mod
# GOFLAGS: no commit in these binaries. To find it, Go runs Git, which refuses a checkout
# that another user owns, as in a container of root: on a CI runner with sudo, or with Docker.
ENGINE_ENV := -e CGO_ENABLED=0 -e GOCACHE=/go/cache -e GOFLAGS=-buildvcs=false
WEB_MOUNTS := -v "$(SRC)":/src:z -v "$(NODEMOD_VOL)":/src/web/node_modules

# `npm ci` begins by deleting all packages, which breaks a running `make dev`, so it only
# runs when package-lock.json has changed.
NPM_CI := cmp -s package-lock.json node_modules/.installed || \
	{ npm ci && cp package-lock.json node_modules/.installed; }

.PHONY: help all build dist assets test-engine web-answers test-web lint-engine lint-shell \
	test-installer test-upgrade test-vm test-race test-release fuzz check-vulnerabilities e2e \
	dev dev-engine dev-web clean distclean

help:
	@echo "bindhole — every target runs in a container via $(CONTAINER) (override: CONTAINER=docker)"
	@echo ""
	@echo "  make build           multi-stage build, web/dist embedded -> bin/bindholed"
	@echo "  make dist            build, then make the files of a release -> bin/release"
	@echo "  make assets          build web/dist and stage it for go:embed"
	@echo "  make test-engine     gofmt check + go vet + go test in $(GO_IMAGE)"
	@echo "  make web-answers     writes the API's answers for the type check of test-web"
	@echo "  make test-web        eslint + prettier + vue-tsc + vitest in $(NODE_IMAGE)"
	@echo "  make lint-engine     staticcheck over the engine"
	@echo "  make lint-shell      shellcheck over the installer and its tests"
	@echo "  make test-installer  installs, upgrades and removes bindhole in $(TEST_IMAGE)"
	@echo "  make e2e             installs it there, and uses it from another machine"
	@echo "  make test-release    does so with the files of make dist, installed as users do"
	@echo "  make test-upgrade    upgrades $(UPGRADE_FROM) to this source there, and goes back"
	@echo "  make test-vm         installs it in a virtual machine with SELinux, which needs /dev/kvm"
	@echo "  make test-race       go test with the race detector"
	@echo "  make fuzz            feeds random input to the parsers, for FUZZ_TIME each"
	@echo "  make check-vulnerabilities  looks for known flaws in the dependencies"
	@echo "  make dev-engine      engine alone on :8080 (password: bindhole)"
	@echo "  make dev             engine :8080 + Vite dev server :5173"
	@echo "  make clean           remove build artifacts (bin/, web/dist, embed staging)"
	@echo "  make distclean       clean + remove cache volumes, image and dev network"

all: test-engine test-web build

# --- build -------------------------------------------------------------------

build:
	$(CONTAINER) build $(PULL) --build-arg VERSION="$(VERSION)" -t bindhole:latest .
	@mkdir -p "$(BIN_DIR)"
	@-$(CONTAINER) rm -f bindhole-extract >/dev/null 2>&1
	@$(CONTAINER) create --name bindhole-extract bindhole:latest none >/dev/null
	@$(CONTAINER) cp bindhole-extract:/usr/local/bin/bindholed "$(BIN_DIR)/bindholed"
	@$(CONTAINER) rm bindhole-extract >/dev/null
	@echo "==> $(BIN_DIR)/bindholed"

# What installer/online-install.sh downloads from a release, in bin/release.
dist: build
	@rm -rf "$(BIN_DIR)/release"
	$(CONTAINER) run --rm -v "$(SRC)":/src:z -w /src "$(GO_IMAGE)" \
		bash release/package.sh "$(VERSION)" bin/bindholed bin/release
	@echo "==> $(BIN_DIR)/release"

assets:
	@echo "==> building web UI in $(NODE_IMAGE), staging dist for go:embed"
	$(CONTAINER) run --rm $(WEB_MOUNTS) -w /src/web "$(NODE_IMAGE)" \
		sh -c '$(NPM_CI) && npm run build'
	@mkdir -p engine/internal/webui/dist
	@find engine/internal/webui/dist -mindepth 1 ! -name .gitkeep -delete
	@cp -a web/dist/. engine/internal/webui/dist/

# --- verification ---------------------------------------------------------------

# Writes web/tests/api-answers.ts anew, which test-web checks against the types of the UI.
web-answers:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -w /src/engine "$(GO_IMAGE)" \
		go test -count=1 -run ForTheWebUI ./internal/api ./internal/bind -write-files

# -count=1: the cache of test results misses changes outside engine/, like in the manpage.
test-engine:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -w /src/engine "$(GO_IMAGE)" \
		sh -c 'u=$$(gofmt -l .); [ -z "$$u" ] || { echo "gofmt needed:"; echo "$$u"; exit 1; }; go vet ./... && go test -count=1 ./...'

test-web:
	$(CONTAINER) run --rm $(WEB_MOUNTS) -w /src/web "$(NODE_IMAGE)" \
		sh -c '$(NPM_CI) && npm run lint && npm run lint:format && npm run typecheck && npm run test'

# What go vet leaves out. It downloads staticcheck the first time.
lint-engine:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -w /src/engine "$(GO_IMAGE)" \
		go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK) ./...

lint-shell:
	$(CONTAINER) run --rm -v "$(SRC)":/src:z -w /src "$(SHELLCHECK_IMAGE)" \
		installer/install.sh installer/uninstall.sh installer/bindhole \
		installer/online-install.sh release/package.sh \
		installer/advanced/Scripts/* installer/advanced/bash-completion/* \
		test/run.sh test/installer/*.sh test/installer/*.bash test/installer/*.bats \
		test/e2e/*.sh test/e2e/*.bats test/upgrade/*.bats test/vm/*.sh test/vm/*.bats \
		engine/internal/bind/testdata/*.sh

# Built without `make assets`, so not into bin/, where it would replace one with the UI.
# The second binary stands for a newer release, to update to.
test-installer:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -w /src/engine "$(GO_IMAGE)" \
		sh -c 'go build -ldflags "-X main.version=v0.0.0-test" -o /src/bin/test/bindholed ./cmd/bindholed && \
			go build -ldflags "-X main.version=v9.9.9-test" -o /src/bin/test/newer/bindholed ./cmd/bindholed'
	$(CONTAINER) build --build-arg BASE="$(TEST_IMAGE)" -t bindhole-test test/installer
	@-$(CONTAINER) rm -f bindhole-test >/dev/null 2>&1
	$(CONTAINER) run -d --rm --name bindhole-test $(TEST_OPTIONS) -v "$(SRC)":/src:ro,z bindhole-test
	@$(CONTAINER) exec bindhole-test bash /src/test/run.sh; rc=$$?; \
		$(CONTAINER) rm -f bindhole-test >/dev/null; exit $$rc

# Builds bin/bindholed anew, so a VERSION of the last build has to be set here again.
e2e: build
	CONTAINER="$(CONTAINER)" TEST_IMAGE="$(TEST_IMAGE)" TEST_OPTIONS="$(TEST_OPTIONS)" \
		NODE_IMAGE="$(NODE_IMAGE)" NODEMOD_VOL="$(NODEMOD_VOL)" NPM_CI='$(NPM_CI)' \
		bash test/e2e/run-e2e.sh
	CONTAINER="$(CONTAINER)" TEST_IMAGE="$(TEST_IMAGE)" TEST_OPTIONS="$(TEST_OPTIONS)" \
		bash test/e2e/run-cluster.sh

# The files of bin/release, installed as users do, before release.yml publishes them.
test-release:
	CONTAINER="$(CONTAINER)" TEST_IMAGE="$(TEST_IMAGE)" TEST_OPTIONS="$(TEST_OPTIONS)" \
		NODE_IMAGE="$(NODE_IMAGE)" NODEMOD_VOL="$(NODEMOD_VOL)" NPM_CI='$(NPM_CI)' \
		RELEASE=bin/release bash test/e2e/run-e2e.sh

# From the last release to this source and back, which needs its tag: git fetch --tags
test-upgrade:
	@rm -rf "$(BIN_DIR)/old" && mkdir -p "$(BIN_DIR)/old/bin"
	git -c safe.directory="*" archive "$(UPGRADE_FROM)" engine installer | tar -x -C "$(BIN_DIR)/old"
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) "$(GO_IMAGE)" sh -c 'cd /src/bin/old/engine && \
		go build -ldflags "-X main.version=$(UPGRADE_FROM)" -o ../bin/bindholed ./cmd/bindholed && \
		cd /src/engine && go build -ldflags "-X main.version=v9.9.9-test" -o ../bin/test/bindholed ./cmd/bindholed'
	$(CONTAINER) build --build-arg BASE="$(TEST_IMAGE)" -t bindhole-test test/installer
	@-$(CONTAINER) rm -f bindhole-test >/dev/null 2>&1
	$(CONTAINER) run -d --rm --name bindhole-test $(TEST_OPTIONS) -v "$(SRC)":/src:ro,z bindhole-test
	@$(CONTAINER) exec bindhole-test bash /src/test/run.sh ../upgrade/upgrade.bats; rc=$$?; \
		$(CONTAINER) rm -f bindhole-test >/dev/null; exit $$rc

# With a kernel of its own: SELinux, and limits of systemd that containers do not apply.
test-vm:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -w /src/engine "$(GO_IMAGE)" \
		go build -ldflags "-X main.version=v0.0.0-test" -o /src/bin/test/bindholed ./cmd/bindholed
	CONTAINER="$(CONTAINER)" bash test/vm/run-vm.sh

# The race detector needs cgo, unlike the build.
test-race:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -e CGO_ENABLED=1 -w /src/engine "$(GO_IMAGE)" \
		go test -race -count=1 ./...

# Feeds the parsers of files that others have written, and the merging of what servers write.
# What it finds goes to testdata/fuzz.
fuzz:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -w /src/engine "$(GO_IMAGE)" sh -c '\
		for test in FuzzParseZone FuzzEditZone FuzzReplaceSets; do \
			go test ./internal/bind -run "^$$test$$" -fuzz "^$$test$$" -fuzztime "$(FUZZ_TIME)" || exit 1; \
		done && \
		go test ./internal/namedconf -run "^FuzzParseConf$$" -fuzz "^FuzzParseConf$$" -fuzztime "$(FUZZ_TIME)" && \
		go test ./internal/cluster -run "^FuzzConverge$$" -fuzz "^FuzzConverge$$" -fuzztime "$(FUZZ_TIME)"'

# Known flaws in what bindholed is made of. This one asks vuln.go.dev and the npm registry.
check-vulnerabilities:
	$(CONTAINER) run --rm $(ENGINE_MOUNTS) $(ENGINE_ENV) -w /src/engine "$(GO_IMAGE)" \
		go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK) ./...
	$(CONTAINER) run --rm $(WEB_MOUNTS) -w /src/web "$(NODE_IMAGE)" npm audit

# --- development ------------------------------------------------------------------

# Fails harmlessly when the network already exists.
CREATE_DEV_NETWORK = $(CONTAINER) network create "$(DEV_NETWORK)" >/dev/null 2>&1 || true

# Stop the containers by name: PID 1 in a container ignores signals it has no
# handler for, so forwarding Ctrl-C alone leaves them running after make exits.
dev:
	@echo "==> starting engine (:8080) + web dev server (:5173) on network $(DEV_NETWORK); Ctrl-C stops both"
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
		-p "$(DEV_BIND):8080:8080" -w /src/engine "$(GO_IMAGE)" \
		sh -c 'trap "exit 130" INT TERM; \
			install -m 600 /src/dev/bindhole.dev.toml /tmp/bindhole.conf; \
			cp /src/dev/named.conf /tmp/; touch /tmp/named.conf.bindhole; \
			useradd --system bindhole-web; mkdir -p /run/bindhole; \
			go build -o /tmp/bindholed ./cmd/bindholed & wait $$! && { \
			/tmp/bindholed --helper --config /tmp/bindhole.conf & helper=$$!; \
			while [ ! -S /run/bindhole/helper.sock ] && kill -0 $$helper; do sleep 0.1; done; \
			/tmp/bindholed --worker --config /tmp/bindhole.conf & worker=$$!; \
			while [ ! -S /run/bindhole/worker.sock ] && kill -0 $$worker; do sleep 0.1; done; \
			exec /tmp/bindholed; }'

dev-web:
	@$(CREATE_DEV_NETWORK)
	@-$(CONTAINER) rm -f $(DEV_WEB) >/dev/null 2>&1
	$(CONTAINER) run --rm $(WEB_MOUNTS) -e BINDHOLE_API="http://$(DEV_ENGINE):8080" \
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
	-$(CONTAINER) rmi bindhole:latest bindhole-vm $(TEST_CONTAINERS) >/dev/null 2>&1 || true
	-$(CONTAINER) volume rm "$(GOCACHE_VOL)" "$(GOMOD_VOL)" "$(NODEMOD_VOL)" >/dev/null 2>&1 || true
	-$(CONTAINER) network rm "$(DEV_NETWORK)" bindhole-e2e bindhole-cluster >/dev/null 2>&1 || true
