# shellcheck shell=bash
# bindhole status, bindhole version

show_status() {
    local answer code=0 url=""
    answer="$(api GET info)" || return
    # The address comes from the config file, which only root can read.
    by_socket || url=" The web UI is at $(web_url)"
    ok "bindholed $(jq -r '.version' <<<"${answer}") runs.${url}"
    if jq -e '.named.reachable' <<<"${answer}" >/dev/null; then
        ok "$(jq -r '.named | "\(.version) runs" + if .boot_time
            then .boot_time | fromdateiso8601 | strflocaltime(" since %Y-%m-%d %H:%M")
            else "" end' <<<"${answer}")"
    else
        fail "bindhole cannot reach BIND: $(jq -r '.named.error' <<<"${answer}")"
        code=1
    fi
    case "$(jq -r '.named.last_reload' <<<"${answer}")" in
        "in progress") info "BIND is just reading its configuration again." ;;
        failed)
            fail "The last reload failed. BIND goes on with the configuration that it had before."
            code=1
            ;;
    esac
    answer="$(api GET zones)" || return
    ok "$(jq -r 'def count($n; $word): "\($n) \($word)" + if $n == 1 then "" else "s" end;
        .zones | count(length; "zone") + " with " + count([.[].records // 0] | add // 0; "record")' <<<"${answer}")"
    if jq -e 'any(.zones[]; .error)' <<<"${answer}" >/dev/null; then
        info "bindhole cannot edit all of them. To see why: bindhole zones list"
    fi
    return "${code}"
}

# show_version also works for users who may not use the API, and if nothing runs.
show_version() {
    echo "bindhole $("${BINDHOLED}" --version)"
    named -v 2>/dev/null || echo "BIND is not installed."
}
