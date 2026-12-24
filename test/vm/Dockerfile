# The disk of the machine of `make test-vm`: Fedora with a kernel of its own, SELinux and what
# the tests need. It has no network, so BIND is there already.
FROM docker.io/library/fedora:latest
RUN dnf install -y --setopt=install_weak_deps=False \
	systemd kernel-core kernel-modules-core selinux-policy-targeted policycoreutils audit \
	iproute sudo diffutils bats expect openssl bind bind-utils curl jq \
	&& useradd someone \
	&& systemctl set-default multi-user.target \
	&& systemctl mask serial-getty@ttyS0.service systemd-firstboot.service \
	&& cp /lib/modules/*/vmlinuz /vmlinuz
COPY installer /src/installer
COPY bin/test /src/bin/test
COPY test /src/test
RUN cp /src/test/vm/vm-test.service /etc/systemd/system/ \
	&& install -m 755 /src/test/vm/inside.sh /usr/local/bin/vm-inside \
	&& systemctl enable vm-test.service auditd.service named.service
