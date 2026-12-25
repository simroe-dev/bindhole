#!/bin/bash
# Runs in the machine. The first start only gives all files their SELinux labels, which an image
# of a container does not have.
set -uo pipefail

if grep -qw vm.step=relabel /proc/cmdline; then
    fixfiles -F -f relabel >/dev/null 2>&1
    sync
    echo "vm: labels are set"
    exit
fi

cd /src/test/installer || exit 1
[[ "$(getenforce)" == Enforcing ]] || { echo "vm: SELinux is not enforcing"; exit 1; }
# An address of its own, as on a server: the machine has no network.
ip link add lan0 type dummy
ip address add 192.0.2.10/24 dev lan0
ip link set lan0 up
# Folders with keys of other services, which the worker's unit hides, labelled as SELinux
# labels them: it may forbid mounting over one. openSUSE has /.snapshots.
keys=(/etc/{ipsec.d,letsencrypt,openvpn,ppp,sssd,wireguard} /.snapshots
    /etc/NetworkManager/system-connections)
mkdir -p "${keys[@]}"
restorecon -R "${keys[@]}"
if bats command.bats ../vm/vm.bats uninstall.bats; then
    echo "vm: all tests passed"
else
    ls -lZ /etc/named.conf* /var/named
    ausearch --input-logs --message AVC --start boot | grep denied | sort -u | tail -n 40
fi
