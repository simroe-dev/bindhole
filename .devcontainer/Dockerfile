# bindhole devcontainer: everything needed to develop the engine, the web UI,
# and the installer — except BIND itself, which only matters for `make e2e`
# (that runs inside its own containers).
FROM docker.io/library/golang:1.26-bookworm

# Node 26 for the web UI (matches node:26-bookworm-slim used by `make test-web`).
RUN apt-get update \
	&& apt-get install -y --no-install-recommends ca-certificates curl gnupg \
	&& mkdir -p /etc/apt/keyrings \
	&& curl -fsSL https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key \
		| gpg --dearmor -o /etc/apt/keyrings/nodesource.gpg \
	&& echo "deb [signed-by=/etc/apt/keyrings/nodesource.gpg] https://deb.nodesource.com/node_26.x nodistro main" \
		> /etc/apt/sources.list.d/nodesource.list \
	&& apt-get update \
	&& apt-get install -y --no-install-recommends nodejs \
	&& rm -rf /var/lib/apt/lists/*

# Shell tooling: make, git, shellcheck, BATS.
RUN apt-get update \
	&& apt-get install -y --no-install-recommends \
		git make bash \
		shellcheck bats \
	&& rm -rf /var/lib/apt/lists/*

# BIND validation tools (named-checkzone / named-checkconf) for manual poking;
# unit tests use a fake validator, e2e uses its own containers.
RUN apt-get update \
	&& apt-get install -y --no-install-recommends bind9utils dnsutils \
	&& rm -rf /var/lib/apt/lists/*

WORKDIR /workspaces/bindhole

CMD ["sleep", "infinity"]
