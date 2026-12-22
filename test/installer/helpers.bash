# shellcheck shell=bash
# What the tests have in common.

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

# reinstall makes a server with bindhole, but without any zones or a password.
reinstall() {
    copy_release
    if [[ -e /usr/lib/bindhole/uninstall.sh ]]; then
        bash /usr/lib/bindhole/uninstall.sh --purge --yes
    fi
    bash "${release}/installer/install.sh" --yes
}

# check CODE COMMAND...: runs a command, like run of bats, and checks its exit code.
check() {
    local code="$1"
    shift
    run "$@"
    if [[ "${status}" -ne "${code}" ]]; then
        printf 'The exit code is %s, not %s. The output is:\n%s\n' "${status}" "${code}" "${output}"
        return 1
    fi
}

# has TEXT...: checks that the last output has all of these texts.
has() {
    local text
    for text in "$@"; do
        if [[ "${output}" != *"${text}"* ]]; then
            printf 'There is no "%s" in this output:\n%s\n' "${text}" "${output}"
            return 1
        fi
    done
}

# has_no TEXT...: checks that the last output has none of these texts.
has_no() {
    local text
    for text in "$@"; do
        if [[ "${output}" == *"${text}"* ]]; then
            printf 'There is a "%s" in this output:\n%s\n' "${text}" "${output}"
            return 1
        fi
    done
}

# on_terminal COMMAND [TEXT ANSWER]...: see terminal.exp. The answers go to expect on
# stdin, because all users can see the arguments of a process.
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

# with_scripts CODE [ARGUMENT]...: runs bash code that can use the functions of the
# bindhole command, and replace some of them.
with_scripts() {
    local code="$1"
    shift
    bash -c 'set -euo pipefail
        for script in "$0"/*; do source "${script}"; done
        '"${code}" "${scripts}" "$@"
}

api() { with_scripts 'api "$@"' "$@"; }

create_zone() {
    api POST zones '{"name": "'"$1"'", "records": [
        {"name": "@", "type": "NS", "data": ["ns1"]},
        {"name": "ns1", "type": "A", "data": ["192.0.2.1"]}]}' >/dev/null
}

# login PASSWORD: prints the HTTP status of a login to the web UI.
login() {
    jq -n --arg password "$1" '$ARGS.named' | curl --silent --output /dev/null --write-out '%{http_code}' \
        --header 'Content-Type: application/json' --data-binary @- "$(with_scripts api_url)/api/auth"
}

# save FILE: keeps a file for restore.
save() { cp -p "$1" "/tmp/${1//\//_}"; }
restore() { cp -p "/tmp/${1//\//_}" "$1"; }
