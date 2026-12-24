# shellcheck shell=bash
# bindhole cluster: this server and others that share their zones.

# cluster_command [COMMAND [ARGUMENT]...]: runs bindhole cluster.
cluster_command() {
    local command="${1:-status}"
    [[ $# -eq 0 ]] || shift
    case "${command}" in
        status) cluster_status ;;
        invite) cluster_invite "$@" ;;
        join) cluster_join "$@" ;;
        remove) cluster_remove "$@" ;;
        leave) cluster_leave "$@" ;;
        *)
            fail "There is no command \"bindhole cluster ${command}\"." \
                "To see all: bindhole help"
            return 2
            ;;
    esac
}

# cluster_misused USAGE: says how to call a command of the cluster.
cluster_misused() {
    fail "Usage: bindhole cluster $1"
    return 2
}

cluster_status() {
    local answer
    answer="$(api GET cluster)" || return
    if jq -e '.cluster | not' <<<"${answer}" >/dev/null; then
        info "This server is in no cluster. To start one:" \
            "bindhole cluster invite"
        return
    fi
    if jq -e '.removed == true' <<<"${answer}" >/dev/null; then
        fail "This server has been removed from its cluster." \
            "To leave it: bindhole cluster leave"
        return 1
    fi
    show_members "${answer}" || return
    show_cluster_state "${answer}"
}

# show_members ANSWER: a table of the servers.
show_members() {
    local lines width name url contact
    width="$(jq '[.members[].name, "Server" | length] | max' <<<"$1")" || return
    lines="$(jq -r '.members[] | [.name, .url, if .self then "this server"
        elif .problem then "problem: " + .problem
        elif .last_contact then .last_contact | fromdateiso8601 |
            strflocaltime("%Y-%m-%d %H:%M")
        else "not yet" end] | join("\u001f")' <<<"$1")" || return
    printf '  %s%-*s  %-28s  %s%s\n' "${COL_BOLD}" "${width}" Server Address \
        "Last contact" "${COL_NC}"
    # The separator cannot be in the values, as api removes control characters.
    while IFS=$'\x1f' read -r name url contact; do
        printf '  %-*s  %-28s  %s\n' "${width}" "${name}" "${url}" "${contact}"
    done <<<"${lines}"
}

# show_cluster_state ANSWER: what waits, does not work or has lost. It fails if
# something does not work.
show_cluster_state() {
    local waiting problems problem count
    waiting="$(jq -r '.waiting | join(", ")' <<<"$1")" || return
    [[ -z "${waiting}" ]] ||
        info "Waiting here for bindhole reload: ${waiting}"
    problems="$(jq -r '.problems | to_entries[] | "\(.key): \(.value)"' \
        <<<"$1")" || return
    while IFS= read -r problem; do
        [[ -z "${problem}" ]] || fail "${problem}"
    done <<<"${problems}"
    count="$(jq '.conflicts | length' <<<"$1")" || return
    [[ "${count}" -eq 0 ]] || info "Conflicting changes: ${count}. See them" \
        "in the web UI, under Settings, Servers."
    [[ -z "${problems}" ]] &&
        jq -e 'all(.members[]; .problem == null)' <<<"$1" >/dev/null
}

# cluster_invite [--url URL]: prints a join string for one new server.
cluster_invite() {
    local url="" answer body
    case "$#/${1:-}" in
        0/) url="$(web_url)" || return ;;
        2/--url) url="$2" ;;
        *)
            cluster_misused "invite [--url https://ns1.example.com:8443]"
            return
            ;;
    esac
    body="$(jq -n --arg url "${url}" '{url: $url}')" || return
    answer="$(api POST cluster/invite "${body}")" || return
    ok "Give this to one new server. It works once, for an hour:"
    jq -r '.join' <<<"${answer}"
    info "On the new server, run: sudo bindhole cluster join"
}

# cluster_join [--url URL] [--yes] [JOIN]: joins after showing what that
# changes. Without JOIN, it asks for it, so that other users cannot see it.
cluster_join() {
    local url="" join="" yes=""
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --url)
                url="${2:-}"
                [[ $# -lt 2 ]] || shift
                ;;
            --yes) yes=yes ;;
            bindhole-join:*) join="$1" ;;
            *)
                cluster_misused "join [--url https://ns2:8443] [--yes]"
                return
                ;;
        esac
        shift
    done
    [[ -n "${join}" ]] || read_join join
    preview_join "${join}" "${url}" || return
    if [[ -z "${yes}" ]]; then
        [[ -t 0 ]] || die "There is no terminal to ask at. To go on, use --yes."
        confirm "Join the cluster?" || die "Nothing has changed."
    fi
    join_request "${join}" "${url}" true >/dev/null || return
    ok "This server has joined. To follow it: bindhole cluster status"
}

# read_join VARIABLE: asks for the join string, or reads it from a pipe.
read_join() {
    [[ ! -t 0 ]] || printf '  [?] Join string of bindhole cluster invite: ' >&2
    IFS= read -r "${1?}" || true
}

# join_request JOIN URL CONFIRM: the answer of the API. The join string goes
# through a pipe, as all users see the arguments of processes.
join_request() {
    local body
    body="$(printf '%s' "$1" | jq -Rs --arg url "$2" --argjson confirm "$3" \
        '{join: gsub("\\s"; ""), url: $url, confirm: $confirm}')" || return
    api POST cluster/membership "${body}"
}

# preview_join JOIN URL: shows what joining changes on this server.
preview_join() {
    local answer list
    answer="$(join_request "$1" "$2" false)" || return
    info "Joining changes this server:"
    list="$(jq -r '.replaced | join(", ")' <<<"${answer}")" || return
    [[ -z "${list}" ]] ||
        printf '      zones that get the records of the cluster: %s\n' "${list}"
    list="$(jq -r '.added | join(", ")' <<<"${answer}")" || return
    [[ -z "${list}" ]] ||
        printf '      zones that all servers get from here: %s\n' "${list}"
    list="$(jq -r '.options | join(", ")' <<<"${answer}")" || return
    [[ -z "${list}" ]] ||
        printf '      options of BIND that get the cluster value: %s\n' \
            "${list}"
    if jq -e '.passwords' <<<"${answer}" >/dev/null; then
        printf '      the web passwords become those of the cluster\n'
    fi
}

# cluster_remove NAME [--yes]: takes another server out of the cluster.
cluster_remove() {
    local name="" yes="" id argument
    for argument in "$@"; do
        case "${argument}" in
            --yes) yes=yes ;;
            *) name="${argument}" ;;
        esac
    done
    if [[ -z "${name}" ]]; then
        cluster_misused "remove NAME [--yes]"
        return
    fi
    id="$(server_id "${name}")" || return
    if [[ -z "${yes}" ]]; then
        confirm "Remove ${name} from the cluster?" || die "Nothing has changed."
    fi
    api DELETE "cluster/members/${id}" >/dev/null || return
    ok "Removed ${name}. It keeps what it has: if you no longer trust it," \
        "change the passwords."
}

# server_id NAME: the ID of the one other server with this name or ID.
server_id() {
    local answer ids
    answer="$(api GET cluster)" || return
    ids="$(jq -r --arg name "$1" '.members[] | select((.self | not) and
        (.name == $name or .id == $name)) | .id' <<<"${answer}")" || return
    case "${ids}" in
        "")
            fail "There is no other server \"$1\"." \
                "To see all: bindhole cluster status"
            ;;
        *$'\n'*)
            fail "Several servers are called $1. Use an ID: ${ids//$'\n'/ }"
            ;;
        *)
            printf '%s' "${ids}"
            return
            ;;
    esac
    return 1
}

# cluster_leave [--yes]: takes this server out of its cluster.
cluster_leave() {
    case "$*" in
        "")
            confirm "Leave the cluster? BIND keeps all zones." ||
                die "Nothing has changed."
            ;;
        --yes) ;;
        *)
            cluster_misused "leave [--yes]"
            return
            ;;
    esac
    api DELETE cluster/membership >/dev/null || return
    ok "This server has left the cluster."
}
