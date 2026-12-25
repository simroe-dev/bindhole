# shellcheck shell=bash
# Shared by the tests.

if [[ -z "${BINDHOLE_TEST:-}" ]]; then
    echo "The tests change the system that they run on. Start them with: make test-installer" >&2
    exit 1
fi

PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

# What an admin copies to a server: the directories bin and installer.
release="/opt/bindhole"
scripts="${release}/installer/advanced/Scripts"

copy_release() {
    rm -rf "${release:?}"
    mkdir -p "${release}/bin"
    cp -R "${BATS_TEST_DIRNAME}/../../installer" "${release}/"
    cp "${BATS_TEST_DIRNAME}/../../bin/test/bindholed" "${release}/bin/"
}

# reinstall: a fresh bindhole, without zones or a password.
reinstall() {
    copy_release
    if [[ -e /usr/lib/bindhole/uninstall.sh ]]; then
        bash /usr/lib/bindhole/uninstall.sh --purge --yes
    fi
    bash "${release}/installer/install.sh" --yes
}

# check CODE COMMAND...: like run of bats, but fails, with the output, unless it exits CODE.
check() {
    local code="$1"
    shift
    run "$@"
    if [[ "${status}" -ne "${code}" ]]; then
        printf 'The exit code is %s, not %s. The output is:\n%s\n' "${status}" "${code}" "${output}"
        return 1
    fi
}

# has TEXT..., has_no TEXT...: a failure shows the output.
has() {
    local text
    for text in "$@"; do
        if [[ "${output}" != *"${text}"* ]]; then
            printf 'There is no "%s" in this output:\n%s\n' "${text}" "${output}"
            return 1
        fi
    done
}

has_no() {
    local text
    for text in "$@"; do
        if [[ "${output}" == *"${text}"* ]]; then
            printf 'There is a "%s" in this output:\n%s\n' "${text}" "${output}"
            return 1
        fi
    done
}

# on_terminal COMMAND [TEXT ANSWER]...: see terminal.exp. Answers go through stdin, as
# all users see the arguments of processes.
on_terminal() {
    if (( $# % 2 == 0 )); then
        echo "on_terminal needs a command, then pairs of a text and an answer" >&2
        return 2
    fi
    local command="$1"
    local -a texts=() answers=()
    shift
    while [[ "$#" -gt 0 ]]; do
        texts+=("$1")
        answers+=("$2")
        shift 2
    done
    printf '%s\n' "${answers[@]}" |
        expect "${BATS_TEST_DIRNAME}/terminal.exp" "${command}" "${texts[@]}"
}

# with_scripts CODE [ARGUMENT]...: lets a test call the bindhole command's functions,
# or replace them with fakes.
with_scripts() {
    local code="$1"
    shift
    bash -c 'set -euo pipefail
        for script in "$0"/*; do source "${script}"; done
        '"${code}" "${scripts}" "$@"
}

api() { with_scripts 'api "$@"' "$@"; }

# The tests restart bindholed more often than systemd allows in 10 seconds.
forget_starts() {
    systemctl reset-failed bindholed bindholed-worker bindholed-helper 2>/dev/null || true
}

# everything: all files that an upgrade must not change.
everything() {
    local named_conf zone_dir
    named_conf="$(bindholed --get bind.named_conf)"
    zone_dir="$(bindholed --get bind.zone_dir)"
    head -n 1000 /etc/bindhole/{bindhole.conf,token} "${named_conf}"* "${zone_dir}"/*
    cat /etc/bindhole/tls/*
}

create_zone() {
    api POST zones '{"name": "'"$1"'", "records": [
        {"name": "@", "type": "NS", "data": ["ns1"]},
        {"name": "ns1", "type": "A", "data": ["192.0.2.1"]}]}' >/dev/null
}

# login PASSWORD: prints the HTTP status. The certificate is self-signed.
login() {
    jq -n --arg password "$1" '$ARGS.named' |
        curl --silent --insecure --output /dev/null --write-out '%{http_code}' \
            --header 'Content-Type: application/json' --data-binary @- \
            "$(with_scripts web_url)/api/auth"
}

# in_unit UNIT SCRIPT: runs it as a start of the unit does, with all its limits, and prints
# its output.
in_unit() {
    local dropin="/etc/systemd/system/$1.service.d/probe.conf" out=/run/bindhole/probe
    mkdir -p "${dropin%/*}"
    printf '%s\n' "$2" >/usr/local/bin/probe
    printf '[Service]\nExecStartPre=/bin/bash -c "bash /usr/local/bin/probe >%s 2>&1"\n' \
        "${out}" >"${dropin}"
    systemctl daemon-reload
    systemctl restart bindholed
    cat "${out}"
    rm -r "${dropin%/*}" /usr/local/bin/probe "${out}"
    systemctl daemon-reload
    systemctl restart bindholed
    forget_starts
}

# in_worker SCRIPT: as in_unit, in bindholed-worker.service.
in_worker() { in_unit bindholed-worker "$1"; }

# make_stranger: a client of BIND that is in no network of this server, as it is behind a
# router. See stranger.
make_stranger() {
    ip netns add stranger
    ip link add to-stranger type veth peer name eth0 netns stranger
    ip address add 10.99.0.1/30 dev to-stranger
    ip link set to-stranger up
    in_stranger ip address add 10.99.0.2/30 dev eth0
    in_stranger ip address add 198.51.100.7/32 dev lo
    in_stranger ip link set lo up
    in_stranger ip link set eth0 up
    ip route add 198.51.100.7/32 via 10.99.0.2
}

# Not ip netns exec, which mounts /sys: the container may not do that.
in_stranger() { nsenter --net=/run/netns/stranger "$@"; }

# flags COMMAND...: the flags of the answer that dig gets, like "qr aa rd ra". The last one
# says that BIND also looks up names of other zones for this client.
flags() {
    "$@" +recurse +time=5 +tries=2 +noall +comments example.com SOA |
        sed -nE 's/^;; flags: ([a-z ]*);.*/\1/p'
}

save() { cp -p "$1" "/tmp/${1//\//_}"; }
restore() { cp -p "/tmp/${1//\//_}" "$1"; }
