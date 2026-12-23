#!/bin/sh
# Installs systemd and what the tests need into an image of a distribution.
set -eu

if command -v apt-get; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get update
    apt-get install -y --no-install-recommends systemd-sysv iproute2 sudo diffutils bats expect openssl
    rm -rf /var/lib/apt/lists/* # like on a server that has not looked for updates lately
    rm -f /usr/sbin/policy-rc.d # in some images, it keeps all services from starting
elif command -v zypper; then
    # 106: installed, but a repository was unreachable.
    zypper --non-interactive install --no-recommends systemd iproute2 sudo diffutils bats expect openssl \
        tar gzip || [ $? -eq 106 ] # the image of Leap has no tar, a server does
else
    dnf install -y --setopt=install_weak_deps=False systemd iproute sudo diffutils bats expect openssl
fi
useradd someone # the tests need a user who is not root
[ -e /sbin/init ] || ln -s /usr/lib/systemd/systemd /sbin/init
