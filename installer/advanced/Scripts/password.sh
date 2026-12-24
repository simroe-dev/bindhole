# shellcheck shell=bash
# bindhole password, bindhole password viewer

# read_password VARIABLE QUESTION: reads a password without showing it.
read_password() {
    printf '  [?] %s: ' "$2" >&2
    IFS= read -rs "${1?}" || true
    echo >&2
}

# change_password takes the password from a prompt or a pipe, never an argument, which all
# users could see. It returns 2 if someone only presses ENTER.
#
# change_password [ROLE]: that of the admin, or with "viewer" the one that only looks.
change_password() {
    local role="${1:-admin}" password="" repeated=""
    if [[ -t 0 ]]; then
        read_password password "New password for the web UI (${role})"
        if [[ -z "${password}" ]]; then
            info "The password stays as it is."
            return 2
        fi
        read_password repeated "The same again"
        if [[ "${password}" != "${repeated}" ]]; then
            fail "The two passwords are not the same."
            return 1
        fi
    # read sets the variable also if the line has no end. But if a command before the pipe
    # fails, nothing comes at all, not even the empty line that removes a viewer.
    elif ! IFS= read -r password && [[ -z "${password}" ]]; then
        fail "Nothing came through the pipe, so the password stays as it is."
        return 1
    fi
    api PUT auth/password "$(printf '%s' "${password}" |
        jq -Rs --arg role "${role}" '{password: ., role: $role}')" || return
    if [[ -z "${password}" ]]; then
        ok "There is no viewer any more."
        return
    fi
    ok "The password is set. Browsers have to log in with it now."
}
