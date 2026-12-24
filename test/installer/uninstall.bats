#!/usr/bin/env bats
# Tests uninstall.sh. Each test goes on with the server as the one before has left it.

# shellcheck source=test/installer/helpers.bash
source "${BATS_TEST_DIRNAME}/helpers.bash"

setup_file() {
    reinstall
    echo "correct horse" | bindhole password
    create_zone example.com
    create_zone example.org
    bindhole reconfig
}

uninstall() { bash /usr/lib/bindhole/uninstall.sh "$@"; }

in_bind() { rndc zonestatus "$1"; }

# --purge must leave no trace of bindhole.
nothing_left() {
    local found
    found="$(
        # group-, passwd- and the like are copies from before these were removed.
        grep -rl bindhole /etc --exclude=hosts --exclude-dir=sudoers.d \
            --exclude=group- --exclude=gshadow- --exclude=passwd- --exclude=shadow-
        find /etc /usr /var -xdev -name "*bindhole*"
    )"
    printf 'This is left:\n%s\n' "${found}"
    [[ -z "${found}" ]]
}

@test "It does nothing without a yes" {
    check 2 uninstall --nonsense
    has "Usage:"
    check 0 uninstall --help
    has "Usage:"
    check 1 sudo -u someone bash /usr/lib/bindhole/uninstall.sh --yes
    has "Run this as root"
    check 1 uninstall </dev/null
    has "use --yes"
    check 1 on_terminal "bash /usr/lib/bindhole/uninstall.sh" "Remove bindhole?" "n"
    has "Nothing has changed."
    check 1 on_terminal "bash /usr/lib/bindhole/uninstall.sh --purge" "Delete all of that?" ""
    has "2 zones:" "example.com" "example.org" "Nothing has changed."

    check 0 bindhole status
    has "2 zones with 4 records"
}

@test "It removes bindhole, but BIND goes on with the zones" {
    zone_dir="$(bindholed --get bind.zone_dir)"
    check 0 on_terminal "bash /usr/lib/bindhole/uninstall.sh" "Remove bindhole?" "y"
    has "Removed bindhole" "/named.conf.bindhole" "${zone_dir}" "/var/lib/bindhole" "/etc/bindhole"

    check 4 systemctl status bindholed
    check 4 systemctl status bindholed-worker
    check 4 systemctl status bindholed-helper
    check 2 getent passwd bindhole-web
    check 2 getent group bindhole-web
    [[ -z "$(command -v bindhole bindholed)" && ! -e /usr/lib/bindhole ]]
    [[ -s /etc/bindhole/token && -n "$(ls /var/lib/bindhole/backups)" ]]
    systemctl restart named
    check 0 in_bind example.com
    check 0 in_bind example.org

    check 1 bash "${release}/installer/uninstall.sh" --yes
    has "bindhole is not installed"
}

@test "A new installation finds everything again" {
    check 0 bash "${release}/installer/install.sh" --yes
    has "2 zones with 4 records"
    has_no "Nobody can log in"
    [[ "$(login "correct horse")" == 200 ]]
}

@test "--purge deletes nothing if it cannot delete all zones" {
    local zone_dir
    zone_dir="$(bindholed --get bind.zone_dir)"
    systemctl stop bindholed
    check 1 uninstall --purge --yes
    has "bindholed does not run" "it has to run"
    systemctl start bindholed

    echo "\$INCLUDE other" >"${zone_dir}/zzz.example.zone" # sorts last, after zones that must survive
    check 1 uninstall --purge --yes
    has "zzz.example.zone: line 1" "cannot delete all zones"
    rm "${zone_dir}/zzz.example.zone"

    # A zone that someone else has declared, with its file among bindhole's.
    local named_conf
    named_conf="$(bindholed --get bind.named_conf)"
    cp "${named_conf}" /root/named.conf.saved
    cp -p "${zone_dir}/example.com.zone" "${zone_dir}/zzz.example.zone"
    sed -i 's/example\.com/zzz.example/g' "${zone_dir}/zzz.example.zone"
    echo "zone \"zzz.example\" { type primary; file \"${zone_dir}/zzz.example.zone\"; };" >>"${named_conf}"
    check 1 uninstall --purge --yes
    has "zzz.example" "outside of" "cannot delete all zones"
    cp /root/named.conf.saved "${named_conf}"
    rm /root/named.conf.saved "${zone_dir}/zzz.example.zone"

    # A zone with locked records.
    api POST zones/example.org/locks '{"name": "ns1", "type": "A"}' >/dev/null
    check 1 uninstall --purge --yes
    has "example.org has locks: ns1 A" "cannot delete all zones"
    api DELETE 'zones/example.org/locks?name=ns1&type=A' >/dev/null

    check 0 bindhole status
    has "2 zones with 4 records"
}

@test "--purge keeps what others have added" {
    local zone_conf zone_dir
    zone_conf="$(bindholed --get bind.zone_conf)"
    zone_dir="$(bindholed --get bind.zone_dir)"
    cp -p "${zone_dir}/example.com.zone" "${zone_dir}/by-hand" # named has to read it
    echo "zone \"by.hand\" { type primary; file \"${zone_dir}/by-hand\"; };" >>"${zone_conf}"
    touch /var/lib/bindhole/backups/notes
    # Locks of a zone that someone has removed by hand.
    mkdir -p /var/lib/bindhole/locks
    echo "[]" >/var/lib/bindhole/locks/gone.example.json
    touch /var/lib/bindhole/locks/notes
    # What a server of a cluster shares.
    mkdir -p /var/lib/bindhole/cluster
    echo '{}' >/var/lib/bindhole/cluster/state.json

    check 0 uninstall --purge --yes
    [[ ! -e /var/lib/bindhole/cluster ]]
    has "named.conf goes on to include ${zone_conf}" "Deleted the zones" "Removed bindhole"
    [[ "$(ls "${zone_dir}")" == by-hand ]]
    [[ "$(ls /var/lib/bindhole/backups)" == notes ]]
    [[ "$(ls /var/lib/bindhole/locks)" == notes ]]
    [[ ! -e /etc/bindhole ]]
    check 0 in_bind by.hand
    check 1 in_bind example.com
    systemctl restart named
    check 0 in_bind by.hand

    # Without that, nothing is left.
    check 0 bash "${release}/installer/install.sh" --yes
    rm "${zone_dir}/by-hand" /var/lib/bindhole/{backups,locks}/notes
    sed -i '/by.hand/d' "${zone_conf}"
    check 0 uninstall --purge --yes
    nothing_left
}

# Else the other servers would delete the zones, too. make e2e tests that with
# three.
@test "--purge of a server of a cluster leaves it first" {
    check 0 bash "${release}/installer/install.sh" --yes
    create_zone example.com
    bindhole reload
    api POST cluster/invite '{}' >/dev/null
    check 0 uninstall --purge --yes
    has "Left the cluster" "Deleted the zones"
    nothing_left
}

@test "--purge leaves BIND as it was before the installation" {
    local named_conf before
    check 0 bash "${release}/installer/install.sh" --yes
    has "Nobody can log in to the web UI yet."
    [[ "$(stat -c '%a %U' /etc/bindhole/bindhole.conf)" == "600 root" ]]
    [[ "$(stat -c '%a %U' /etc/bindhole/token)" == "600 root" ]]
    named_conf="$(bindholed --get bind.named_conf)"
    create_zone example.net
    check 0 uninstall --purge --yes
    before="$(head -n 1000 "${named_conf}"*)"
    [[ "${before}" != *"version none;"* && "${before}" != *"allow-transfer { none; };"* ]]

    check 0 bash "${release}/installer/install.sh" --yes
    create_zone example.com
    # Statistics add to bindhole's file, which has to go all the same.
    api PUT statistics '{"enabled": true}' >/dev/null
    check 0 api GET statistics
    has '"enabled": true' '"example.com": {'
    check 0 bindhole reload
    check 0 on_terminal "bash /usr/lib/bindhole/uninstall.sh --purge" "Delete all of that?" "yes"
    has "1 zones:" "example.com" "Deleted the backups and the configuration"
    [[ "$(head -n 1000 "${named_conf}"*)" == "${before}" ]]
    nothing_left
    check 0 systemctl is-active named
    check 1 in_bind example.com
}
