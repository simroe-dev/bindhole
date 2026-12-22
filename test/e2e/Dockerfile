# The client of `make e2e`: another machine, which uses the web UI like a browser does
# and asks BIND for records.
FROM docker.io/library/debian:bookworm-slim
RUN apt-get update \
	&& apt-get install -y --no-install-recommends bats bind9-dnsutils curl jq \
	&& rm -rf /var/lib/apt/lists/*
