#!/usr/bin/env bash
# Runs on the server of `make test-release`: installs from the files of a release
# in DIR, laid out as GitHub serves them, with the one-line installer.
#
# usage: install-release.sh DIR
set -euo pipefail

# A server that the one-line installer runs on has curl already.
install_curl() {
    command -v curl >/dev/null && return
    if command -v apt-get >/dev/null; then
        apt-get update -qq
        apt-get install -qq -y --no-install-recommends curl
    elif command -v dnf >/dev/null; then
        dnf install -q -y curl
    else
        zypper --non-interactive install curl
    fi
}

main() {
    # In /tmp, as AppArmor on some hosts keeps curl from reading files elsewhere.
    local dir="$1" releases=/tmp/releases version
    version="$(<"${dir}/VERSION")"
    mkdir -p "${releases}/download/${version}" "${releases}/latest/download"
    cp "${dir}"/* "${releases}/download/${version}/"
    cp "${dir}/VERSION" "${dir}/online-install.sh" \
        "${releases}/latest/download/"
    install_curl
    curl -fsSL "file://${releases}/latest/download/online-install.sh" |
        BINDHOLE_RELEASES="file://${releases}" bash -s -- --yes --no-tls
}

main "$@"
