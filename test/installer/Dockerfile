# A distribution like on a small server, for `make test-installer` and `make e2e`: with
# systemd, and without BIND and the other packages that the installer has to install itself.
ARG BASE=docker.io/library/debian:bookworm
FROM ${BASE}
COPY prepare.sh /
RUN sh /prepare.sh
# The tests change the system that they run on. This says that they may.
ENV BINDHOLE_TEST=yes
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
