# shellcheck shell=bash
# Shared by the bindhole command, the installer and the uninstaller.

readonly BINDHOLED="/usr/local/bin/bindholed"
# bindholed answers members of the group bindhole at the first one, without sudo, and root at
# the second one.
readonly SOCKET="/run/bindhole/bindhole.sock"
readonly ROOT_SOCKET="/run/bindhole/worker.sock"
# The web UI runs as this user, which has no rights.
# shellcheck disable=SC2034 # install.sh and uninstall.sh use it
readonly WEB_USER="bindhole-web"
# bindholed-sync sends the messages of a cluster as this user, which has no rights.
# shellcheck disable=SC2034 # install.sh and uninstall.sh use it
readonly SYNC_USER="bindhole-sync"

ok() { printf '  %s %s\n' "${TICK}" "$*"; }
info() { printf '  %s %s\n' "${INFO}" "$*"; }
fail() { printf '  %s %s\n' "${CROSS}" "$*" >&2; }
die() {
    fail "$@"
    exit 1
}

# setting KEY, like bind.zone_dir: asks bindholed, so that it and the scripts never read
# the config file differently.
setting() { "${BINDHOLED}" --get "$1"; }

# by_socket: whether this user asks bindholed through its socket. Only root can
# read the token and the config file.
by_socket() {
    [[ "${EUID}" -ne 0 && " $(id -nG) " == *" bindhole "* ]] || return 1
    # systemd removes the directory of the socket when bindholed stops. A
    # directory without a socket is that of a bindholed which could not make
    # one, and then there is still sudo.
    [[ -S "${SOCKET}" || ! -d "${SOCKET%/*}" ]]
}

# web_url: where other machines reach bindholed, if it lets them.
web_url() {
    local listen host
    listen="$(setting listen)" || return
    host="${listen%:*}"
    case "${host}" in
        "" | 0.0.0.0 | "[::]")
            # The fourth column of the first line is like 192.0.2.1/24.
            read -r _ _ _ host _ < <(ip -4 -oneline address show scope global 2>/dev/null) || true
            host="${host%/*}"
            ;;
    esac
    url_at "${host:-${HOSTNAME}}" "${listen##*:}"
}

# url_at HOST PORT: the web UI at HOST, where PORT is that of listen.
url_at() {
    local host="$1" port="$2" tls
    tls="$(setting tls)" || return
    if [[ "${tls}" != true ]]; then
        printf 'http://%s:%s\n' "${host}" "${port}"
        return
    fi
    port="$(setting tls_port)" || return
    printf 'https://%s:%s\n' "${host}" "${port}"
}

not_running() {
    fail "bindholed does not run. To see why: systemctl status bindholed bindholed-worker bindholed-helper"
}

# ask_socket PATH: asks bindholed through its socket, and prints the answer and
# the HTTP status.
ask_socket() {
    local answer
    if [[ ! -S "${SOCKET}" ]]; then
        not_running
        return 1
    fi
    if ! answer="$("${BINDHOLED}" --ask "$1" 2>&1)"; then
        fail "bindholed does not answer at ${SOCKET}: ${answer%%$'\n'*}"
        return 1
    fi
    printf '%s' "${answer}"
}

# ask_as_root METHOD PATH [JSON]: the same for root, who may do everything. The JSON, which can
# hold a password, goes through a pipe: all users see the arguments of processes.
ask_as_root() {
    local answer
    if [[ ! -S "${ROOT_SOCKET}" ]]; then
        not_running
        return 1
    fi
    if ! answer="$(printf '%s' "${3:-}" | "${BINDHOLED}" --api "$1 $2" 2>&1)"; then
        fail "bindholed does not answer: ${answer%%$'\n'*}"
        return 1
    fi
    printf '%s' "${answer}"
}

# api METHOD PATH [JSON]: prints the answer, or why it failed to stderr.
api() {
    local answer status message
    if by_socket; then
        answer="$(ask_socket "$2")" || return
    else
        answer="$(ask_as_root "$@")" || return
    fi
    status="${answer##*$'\n'}"
    answer="${answer%$'\n'*}"
    if [[ "${status}" != 2* ]]; then
        # It can quote a zone file, so it must not control the terminal either.
        message="$(jq -r '.error.message // empty | gsub("[[:cntrl:]]"; " ")' <<<"${answer}" 2>/dev/null)" || true
        fail "${message:-bindholed answers with the HTTP status ${status}.}"
        return 1
    fi
    # Names and texts from zone files must not control the terminal.
    jq 'walk(if type == "string" then gsub("[[:cntrl:]]"; " ") else . end)' <<<"${answer}"
}

# confirm QUESTION: fails unless the answer is yes.
confirm() {
    local answer=""
    read -rp "  [?] $1 [y/N] " answer || true
    [[ "${answer}" =~ ^[yY]([eE][sS])?$ ]]
}

# quietly COMMAND...: shows the output only if the command fails.
quietly() {
    local output
    output="$("$@" 2>&1 </dev/null)" && return
    local code=$?
    printf '%s\n' "${output}" >&2
    return "${code}"
}
