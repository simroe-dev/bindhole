#!/bin/bash
# Makes the files of a release, for `make dist` and the installer tests.
#
# usage: package.sh VERSION BINARY DIR
#
# DIR gets what installer/online-install.sh downloads: the tarball with
# BINARY and the installer, its checksum, VERSION and online-install.sh itself.
set -euo pipefail
umask 022

readonly tarball="bindhole-linux-amd64.tar.gz"
stage="" # what goes into the tarball

die() {
    printf '%s\n' "$*" >&2
    exit 1
}

main() {
    local version="$1" binary="$2" dir="$3" root
    [[ "$(uname -m)" == x86_64 ]] || die "Releases are for x86_64 only."
    root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
    stage="$(mktemp -d)"
    trap 'rm -rf -- "${stage:?}"' EXIT
    # The layout that install.sh expects: the binary beside installer/.
    mkdir -p "${stage}/bindhole/bin" "${dir}"
    install -m 755 "${binary}" "${stage}/bindhole/bin/bindholed"
    cp -R "${root}/installer" "${root}/LICENSE" "${stage}/bindhole/"
    # Editors and tools leave hidden files behind.
    tar -czf "${dir}/${tarball}" --owner=0 --group=0 --exclude='.*' \
        -C "${stage}" bindhole
    (cd "${dir}" && sha256sum "${tarball}" >SHA256SUMS)
    printf '%s\n' "${version}" >"${dir}/VERSION"
    install -m 755 "${root}/installer/online-install.sh" \
        "${dir}/online-install.sh"
}

[[ "$#" -eq 3 ]] || die "usage: package.sh VERSION BINARY DIR"
main "$@"
