# shellcheck shell=bash
# What the bindhole command, the installer and the uninstaller have in common.

readonly BINDHOLED="/usr/local/bin/bindholed"

ok() { printf '  %s %s\n' "${TICK}" "$*"; }
info() { printf '  %s %s\n' "${INFO}" "$*"; }
fail() { printf '  %s %s\n' "${CROSS}" "$*" >&2; }
die() {
    fail "$@"
    exit 1
}

# setting KEY: prints a setting of bindholed, like bind.zone_dir. The answer comes from
# bindholed itself, so that it and the scripts never read the config file differently.
setting() { "${BINDHOLED}" --get "$1"; }

# api_url: prints where this machine can reach bindholed.
api_url() {
    local listen host
    listen="$(setting listen)" || return
    host="${listen%:*}"
    case "${host}" in
        "" | 0.0.0.0) host="127.0.0.1" ;; # bindholed listens on all addresses
        "[::]") host="[::1]" ;;
    esac
    printf 'http://%s:%s\n' "${host}" "${listen##*:}"
}

# web_url: prints where other machines can reach bindholed, as far as it lets them.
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
    printf 'http://%s:%s\n' "${host:-${HOSTNAME}}" "${listen##*:}"
}

# api METHOD PATH [JSON]: sends a request to bindholed and prints the answer. If that
# does not work, it prints the reason to stderr and fails.
#
# The API token and the JSON, which can have a password in it, go to curl through pipes,
# because all users can see the arguments of a process. --disable and --noproxy keep curl
# from sending them to a proxy.
api() {
    local method="$1" path="$2" json="${3:-}" url token_file answer status message
    local body=()
    url="$(api_url)" || return
    token_file="$(setting auth.token_file)" || return
    # While bindholed does not run, its port is free for all users, and one of them could
    # be waiting there for the token.
    if ! systemctl is-active --quiet bindholed; then
        fail "bindholed does not run. To see why: systemctl status bindholed"
        return 1
    fi
    if [[ -n "${json}" ]]; then
        body=(--header 'Content-Type: application/json' --data-binary @-)
    fi
    if ! answer="$(printf '%s' "${json}" | curl --disable --noproxy '*' --silent --show-error \
        --connect-timeout 5 --max-time 200 --request "${method}" "${body[@]}" \
        --header @<(printf 'Authorization: Bearer %s\n' "$(<"${token_file}")") \
        --write-out '\n%{http_code}' "${url}/api/${path}" 2>&1)"; then
        fail "bindholed does not answer at ${url}: ${answer%%$'\n'*}"
        return 1
    fi
    status="${answer##*$'\n'}"
    answer="${answer%$'\n'*}"
    if [[ "${status}" != 2* ]]; then
        message="$(jq -r '.error.message // empty' <<<"${answer}" 2>/dev/null)" || true
        fail "${message:-bindholed answers with the HTTP status ${status}.}"
        return 1
    fi
    # Names and texts from zone files must not control the terminal.
    jq 'walk(if type == "string" then gsub("[[:cntrl:]]"; " ") else . end)' <<<"${answer}"
}

# confirm QUESTION: asks on the terminal, and fails unless the answer is yes.
confirm() {
    local answer=""
    read -rp "  [?] $1 [y/N] " answer || true
    [[ "${answer}" =~ ^[yY]([eE][sS])?$ ]]
}

# quietly COMMAND...: runs a command and shows its output only if it fails.
quietly() {
    local output
    output="$("$@" 2>&1 </dev/null)" && return
    local code=$?
    printf '%s\n' "${output}" >&2
    return "${code}"
}
