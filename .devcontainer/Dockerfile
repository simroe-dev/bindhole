# For developing the engine, the web UI and the installer. No BIND server: what needs one
# runs in containers of its own.
FROM docker.io/library/golang:1.26-bookworm

# Node 26, as `make test-web` uses.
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

RUN apt-get update \
	&& apt-get install -y --no-install-recommends \
		git make bash \
		shellcheck bats \
	&& rm -rf /var/lib/apt/lists/*

# named-checkzone and named-checkconf to try by hand; the tests use stand-ins or their
# own containers.
RUN apt-get update \
	&& apt-get install -y --no-install-recommends bind9utils dnsutils \
	&& rm -rf /var/lib/apt/lists/*

WORKDIR /workspaces/bindhole

CMD ["sleep", "infinity"]
