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

# request METHOD PATH [CURL OPTION]...: without the scripts, which are those of
# the new version. The certificate is self-signed.
request() {
    curl --silent --show-error --fail --insecure --request "$1" \
        --header "Authorization: Bearer $(</etc/bindhole/token)" \
        --header 'Content-Type: application/json' \
        "https://127.0.0.1:8443/api/$2" "${@:3}"
}

@test "The old release works" {
    copy_release
    check 0 install_old
    echo "${password}" | bindhole password
    request POST zones --output /dev/null --data '{"name": "kept.test",
        "records": [{"name": "@", "type": "NS", "data": ["ns1"]},
            {"name": "ns1", "type": "A", "data": ["192.0.2.1"]}]}'
    request POST zones/kept.test/locks --output /dev/null \
        --data '{"name": "ns1", "type": "A"}'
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
    # The lock of the old release now notes what it keeps.
    jq -e '.[0].kept.records | contains("192.0.2.1")' \
        /var/lib/bindhole/locks/kept.test.json >/dev/null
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
    request GET zones/kept.test/locks |
        jq -e '.locks[0].name == "ns1"' >/dev/null
    check 0 install_new
    check 0 systemctl is-active bindholed bindholed-worker bindholed-helper bindholed-sync
    works
}

@test "--purge also removes what the old release has made" {
    request DELETE 'zones/kept.test/locks?name=ns1&type=A'
    check 0 bash /usr/lib/bindhole/uninstall.sh --purge --yes
    [[ ! -e /etc/bindhole && ! -e /var/lib/bindhole ]]
    check 0 systemctl is-active named
}
