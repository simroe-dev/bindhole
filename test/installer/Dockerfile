# For `make test-installer` and `make e2e`: like a small server, with systemd, but without
# BIND and the other packages that the installer has to install.
ARG BASE=docker.io/library/debian:bookworm
FROM ${BASE}
COPY prepare.sh /
RUN sh /prepare.sh
# The tests change the system, so they only run where this allows it.
ENV BINDHOLE_TEST=yes
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
