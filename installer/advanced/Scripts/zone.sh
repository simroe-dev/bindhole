# shellcheck shell=bash
# bindhole zones list

list_zones() {
    local answer width name records serial error url="."
    answer="$(api GET zones)" || return
    if jq -e '.zones == []' <<<"${answer}" >/dev/null; then
        by_socket || url=": $(web_url)"
        info "There are no zones yet. You can create one in the web UI${url}"
        return
    fi
    width="$(jq '[.zones[].name, "Zone" | length] | max' <<<"${answer}")"
    printf '  %s%-*s  %7s  %10s%s\n' "${COL_BOLD}" "${width}" Zone Records Serial "${COL_NC}"
    # The separator cannot be in the values, as api removes all control characters.
    while IFS=$'\x1f' read -r name records serial error; do
        if [[ -n "${error}" ]]; then
            printf '  %-*s  %s\n' "${width}" "${name}" "${error}"
        else
            printf '  %-*s  %7s  %10s\n' "${width}" "${name}" "${records}" "${serial}"
        fi
    done < <(jq -r '.zones[] | [.name, .records, .serial, .error] | map(. // "" | tostring) | join("\u001f")' <<<"${answer}")
}
