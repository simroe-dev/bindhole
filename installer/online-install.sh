#!/bin/bash
# Installs bindhole from a release on GitHub, or updates it, without a copy of
# the repository:
#   r=https://github.com/simroe-dev/bindhole/releases
#   curl -fsSL "$r/latest/download/online-install.sh" | bash
# `bindhole update` runs the installed copy of this script.
# It only fetches a release. The release's own install.sh installs it.
set -euo pipefail
umask 022

PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
# The tests point it at releases of their own.
readonly releases="${BINDHOLE_RELEASES:-https://github.com/simroe-dev/bindhole/releases}"
readonly tarball="bindhole-linux-amd64.tar.gz"
readonly bindholed="/usr/local/bin/bindholed"
check=""     # set by --check
update=""    # set by --update
version=""   # set by --version
web=""       # set by --tls and --system-ports, which change an installation
options=()   # what the installer gets
installed="" # the version of the installed bindholed
target=""    # the version to install
work=""      # a directory for the download
sum=""       # its checksum

info() { printf '  [i] %s\n' "$*"; }
ok() { printf '  [✓] %s\n' "$*"; }
fail() { printf '  [✗] %s\n' "$*" >&2; }
die() {
    fail "$@"
    exit 1
}

# as_root COMMAND...: with sudo for a user who is not root.
as_root() {
    if [[ "${EUID}" -eq 0 ]]; then
        "$@"
    else
        sudo "$@"
    fi
}

usage() {
    cat <<'TEXT'
Usage: bash online-install.sh [OPTIONS], or bindhole update [OPTIONS]

Installs bindhole from a release on GitHub, or updates it. To install, a user
who is not root is asked for sudo.

  --check         only show the installed and the newest version
  --version V     install release V, such as v1.2.1, also an older one
  --yes           do not ask any questions, not even for a web UI password
  --tls           use TLS for the web UI, as a new installation does anyway
  --no-tls        no TLS for a new installation: others on the network can then read the
                  password
  --system-ports  port 80 in place of 8080, and with TLS 443 in place of 8443
TEXT
}

parse_arguments() {
    while [[ "$#" -gt 0 ]]; do
        case "$1" in
            --check) check=yes ;;
            --update) update=yes ;; # `bindhole update` sets it
            --version)
                [[ "$#" -ge 2 ]] || die "--version needs a version, such as v1.2.1."
                version="$2"
                shift
                ;;
            --yes | --no-tls) options+=("$1") ;;
            --tls | --system-ports)
                options+=("$1")
                web=yes
                ;;
            -h | --help)
                usage
                exit
                ;;
            *)
                usage >&2
                exit 2
                ;;
        esac
        shift
    done
}

# What installing needs, and --check does not.
require_system() {
    local command
    [[ "$(uname -m)" == x86_64 ]] ||
        die "The releases are for x86_64 only. Build bindhole from source instead."
    for command in tar gzip sha256sum; do
        command -v "${command}" >/dev/null || die "${command} is missing. Install it first."
    done
}

# Asks for sudo's password now, not after the download.
require_root() {
    [[ "${EUID}" -ne 0 ]] || return 0
    command -v sudo >/dev/null || die "Run this as root: sudo is not installed."
    info "Installing needs root, so sudo may ask for your password."
    sudo true || die "Run this as root, or as a user who may use sudo."
}

# is_version TEXT: whether it names a release. Only such a text goes into a URL.
is_version() {
    [[ "$1" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]
}

# is_newer A B: whether version A is newer than B.
is_newer() {
    local mark="~" a b newest
    # For sort -V, "~" comes before anything: v1.2.0-rc1 is older than v1.2.0.
    a="${1//-rc/${mark}rc}"
    b="${2//-rc/${mark}rc}"
    newest="$(printf '%s\n' "${a}" "${b}" | sort -V | tail -n 1)"
    [[ "${a}" != "${b}" && "${newest}" == "${a}" ]]
}

# fetch NAME [FILE]: downloads NAME of the releases, like latest/download/VERSION,
# into FILE, or prints it.
fetch() {
    local url="${releases}/$1"
    curl -fsSL --proto '=https,file' --proto-redir '=https' \
        --connect-timeout 30 --max-time 600 -o "${2:--}" "${url}" ||
        die "Could not download ${url}"
}

read_installed() {
    [[ -x "${bindholed}" ]] || return 0
    # One that does not run is replaced like any other.
    installed="$("${bindholed}" --version 2>/dev/null)" || installed=""
}

find_target() {
    target="${version}"
    if [[ -z "${target}" ]]; then
        target="$(fetch latest/download/VERSION)" || exit 1
    fi
    is_version "${target}" || die "This is not a version, such as v1.2.1: ${target}"
}

show_versions() {
    if [[ -z "${installed}" ]]; then
        info "bindhole is not installed. The newest release is ${target}."
    elif is_newer "${target}" "${installed}"; then
        info "bindhole ${installed} is installed. The newest release is ${target}."
        info "To update: bindhole update"
    else
        ok "bindhole ${installed} is installed, and there is no newer release."
    fi
}

# is_done: whether there is nothing to install. Without --version, it never goes
# back.
is_done() {
    [[ -z "${version}" && -n "${installed}" ]] || return 1
    if is_newer "${installed}" "${target}"; then
        info "bindhole ${installed} is newer than ${target}, the newest release."
        info "To install that one: bindhole update --version ${target}"
        return 0
    fi
    # Without --update, installing again repairs it, as install.sh does.
    [[ -n "${update}" && -z "${web}" ]] || return 1
    [[ "${installed}" == "${target}" ]] || return 1
    ok "bindhole ${installed} is the newest release."
}

# is_intact FILE SUM: whether FILE has this checksum.
is_intact() { printf '%s  %s\n' "$2" "$1" | sha256sum --check --quiet; }

# download: puts the release into the directory work. The checksum stays in
# memory, as any program of this user could change a file.
download() {
    info "Downloading bindhole ${target} ..."
    sum="$(fetch "download/${target}/SHA256SUMS" |
        sed -n "s/  ${tarball}\$//p")" || exit 1
    fetch "download/${target}/${tarball}" "${work}/${tarball}"
    is_intact "${work}/${tarball}" "${sum}" ||
        die "The download does not match its checksum. Nothing has changed."
}

# install_copy FILE SUM [OPTION]...: runs as root. It checks and unpacks a copy
# that only root can change, as FILE belongs to the user who started this.
install_copy() {
    local file="$1" sum="$2"
    shift 2
    copy="$(mktemp -d)"
    trap 'rm -rf -- "${copy:?}"' EXIT
    cp -- "${file}" "${copy}/release.tar.gz"
    is_intact "${copy}/release.tar.gz" "${sum}" ||
        die "The download has changed since its check. Nothing is installed."
    tar -xzf "${copy}/release.tar.gz" --no-same-owner -C "${copy}"
    bash "${copy}/bindhole/installer/install.sh" "$@"
}

# Under `curl | bash`, stdin is this script, so the installer asks on the
# terminal. Without one, it says to use --yes.
run_installer() {
    local input="/dev/null" functions
    if { true </dev/tty; } 2>/dev/null; then
        input="/dev/tty"
    fi
    # Root gets the code from memory too, not from a file of the user.
    functions="$(declare -f fail die is_intact install_copy)"
    as_root bash -c "set -euo pipefail
        ${functions}
        install_copy \"\$@\"" install "${work}/${tarball}" "${sum}" \
        "${options[@]}" <"${input}"
}

explain_failure() {
    fail "The installer of bindhole ${target} ended with an error."
    info "Once that is corrected, run the same command again."
    # Only releases from 1.2.0 on, its candidates included, have files.
    if is_version "${installed}" && [[ "${installed}" != "${target}" ]] &&
        ! is_newer v1.2.0-rc1 "${installed}"; then
        info "To go back: bindhole update --version ${installed}"
    fi
}

main() {
    parse_arguments "$@"
    command -v curl >/dev/null || die "curl is missing. Install it first."
    if [[ -n "${check}" ]]; then
        version="" # --check is about the newest release
    else
        require_system
    fi
    work="$(mktemp -d)"
    trap 'rm -rf -- "${work:?}"' EXIT
    read_installed
    find_target
    if [[ -n "${check}" ]]; then
        show_versions
    elif ! is_done; then
        require_root
        download
        if ! run_installer; then
            explain_failure
            exit 1
        fi
    fi
}

# A piped script has no file, so BASH_SOURCE is empty then. The tests source it.
if [[ "${BASH_SOURCE[0]:-$0}" == "$0" ]]; then
    main "$@"; exit
fi
