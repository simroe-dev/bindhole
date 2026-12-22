# shellcheck shell=bash
# bindhole password

# read_password VARIABLE QUESTION: reads a password without showing it.
read_password() {
    printf '  [?] %s: ' "$2" >&2
    IFS= read -rs "${1?}" || true
    echo >&2
}

# change_password sets the password of the web UI. It asks for it, or takes it from a
# pipe. It is no argument of the command, as all users can see those. The exit code is 2
# if someone only presses ENTER.
change_password() {
    local password="" repeated=""
    if [[ -t 0 ]]; then
        read_password password "New password for the web UI"
        if [[ -z "${password}" ]]; then
            info "The password stays as it is."
            return 2
        fi
        read_password repeated "The same again"
        if [[ "${password}" != "${repeated}" ]]; then
            fail "The two passwords are not the same."
            return 1
        fi
    else
        IFS= read -r password || true # it also sets the variable if the line has no end
    fi
    api PUT auth/password "$(printf '%s' "${password}" | jq -Rs '{password: .}')" || return
    ok "The password is set. Browsers have to log in with it now."
}
