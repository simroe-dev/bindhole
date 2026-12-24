#!/usr/bin/env bats
# Upgrades a released bindhole to this source, and goes back: make test-upgrade

BATS_TEST_DIRNAME="${BATS_TEST_DIRNAME%/*}/installer"
# shellcheck source=test/installer/helpers.bash
source "${BATS_TEST_DIRNAME}/helpers.bash"

old=/src/bin/old
password="correct horse"

install_old() { bash "${old}/installer/install.sh" --yes; }
install_new() { bash "${release}/installer/install.sh" --yes "$@"; }

# works: BIND, the login and the command, with everything that the old version has made.
works() {
    check 0 bindhole status
    has "1 zone with 2 records" "BIND 9."
    check 0 dig @127.0.0.1 +short ns1.kept.test A
    [[ "${output}" == 192.0.2.1 ]]
    [[ "$(login "${password}")" == 200 ]]
    [[ -z "$(systemctl list-units --failed --plain --no-legend 'bindhole*')" ]]
}

@test "The old release works" {
    copy_release
    check 0 install_old
    echo "${password}" | bindhole password
    # Not create_zone, whose scripts are those of the new version. The certificate is
    # self-signed.
    curl --silent --show-error --fail --insecure --output /dev/null \
        --header "Authorization: Bearer $(</etc/bindhole/token)" \
        --header 'Content-Type: application/json' https://127.0.0.1:8443/api/zones \
        --data '{"name": "kept.test", "records": [
            {"name": "@", "type": "NS", "data": ["ns1"]},
            {"name": "ns1", "type": "A", "data": ["192.0.2.1"]}]}'
    bindhole reload
    works
}

@test "An upgrade keeps everything" {
    local config
    config="$(</etc/bindhole/bindhole.conf)"
    check 0 install_new
    [[ "$(</etc/bindhole/bindhole.conf)" == "${config}" ]]
    [[ "$(bindholed --get tls)" == true ]]
    check 0 systemctl is-active bindholed bindholed-worker bindholed-helper bindholed-sync
    works
    # The first change of a zone that the old version has made.
    api POST zones/kept.test/records '{"name": "www", "type": "A", "data": ["192.0.2.80"]}' >/dev/null
    check 0 bindhole reload
    [[ "$(dig @127.0.0.1 +short www.kept.test A)" == 192.0.2.80 ]]
    api GET zones/kept.test/history | jq -e '.versions | length > 0'
    local id
    id="$(api GET 'zones/kept.test/records?name=www' | jq -r '.records[0].id')"
    api DELETE "zones/kept.test/records/${id}"
    check 0 bindhole reload
}

@test "The old release works again after going back, and so does another upgrade" {
    forget_starts
    check 0 install_old
    works
    check 0 systemctl is-active bindholed
    check 0 install_new
    check 0 systemctl is-active bindholed bindholed-worker bindholed-helper bindholed-sync
    works
}

@test "--purge also removes what the old release has made" {
    check 0 bash /usr/lib/bindhole/uninstall.sh --purge --yes
    [[ ! -e /etc/bindhole && ! -e /var/lib/bindhole ]]
    check 0 systemctl is-active named
}
