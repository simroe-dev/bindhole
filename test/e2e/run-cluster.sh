#!/bin/bash
# Tests a cluster of bindhole servers: three of them, in containers of their
# own, which get cut off from each other. BIND on each of them has to serve the
# same. Start this with: make e2e
# Exemption: over 200 lines because the steps of the test are one flat list.
set -euo pipefail

if [[ -z "${CONTAINER:-}" ]]; then
    echo "Start this with: make e2e" >&2
    exit 1
fi
read -ra container <<<"${CONTAINER}"
read -ra options <<<"${TEST_OPTIONS}"
src="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
readonly src
readonly network="bindhole-cluster"
readonly image="bindhole-e2e-server"
readonly servers=(ns1 ns2 ns3)

clean_up() {
    local server
    for server in "${servers[@]}"; do
        "${container[@]}" rm -f "bindhole-${server}" >/dev/null 2>&1 || true
    done
    "${container[@]}" network rm "${network}" >/dev/null 2>&1 || true
}

# on SERVER COMMAND...: runs a command there.
on() {
    local server="$1"
    shift
    "${container[@]}" exec -i "bindhole-${server}" "$@"
}

# api SERVER "METHOD path" [JSON]: prints the answer of the API, and fails
# unless it is a success.
api() {
    local answer status
    answer="$(printf '%s' "${3:-}" | on "$1" bindholed --api "$2")" || return
    status="${answer##*$'\n'}"
    printf '%s\n' "${answer%$'\n'*}"
    [[ "${status}" == 2* ]]
}

# field SERVER "METHOD path" JQ: the part of an answer that the jq filter picks.
field() {
    local answer
    answer="$(api "$1" "$2")" || return
    printf '%s' "${answer}" | on "$1" jq -c -r "$3"
}

# refused SERVER "METHOD path" JSON: the API has to refuse this.
refused() {
    local answer
    if answer="$(api "$@")"; then
        echo "$1 did not refuse $2: ${answer}" >&2
        return 1
    fi
}

# becomes TEXT COMMAND...: waits until the command prints TEXT.
becomes() {
    local text="$1" output
    shift
    for _ in {1..90}; do
        output="$("$@" 2>&1)" || true
        if [[ "${output}" == "${text}" ]]; then
            return
        fi
        sleep 1
    done
    printf 'The output of "%s" is:\n%s\nIt should be:\n%s\n' \
        "$*" "${output}" "${text}"
    return 1
}

answer_of() {
    on "$1" dig @127.0.0.1 +norecurse +short "$2" A | sort | paste -sd ' '
}
serial_of() {
    on "$1" dig @127.0.0.1 +norecurse +short "$2" SOA | cut -d ' ' -f 3
}

# agree ZONE NAME ADDRESSES: all servers answer ADDRESSES for NAME, with one
# serial.
agree() {
    local server serial
    for server in "${servers[@]}"; do
        becomes "$3" answer_of "${server}" "$2"
    done
    serial="$(serial_of "${servers[0]}" "$1")"
    for server in "${servers[@]}"; do
        becomes "${serial}" serial_of "${server}" "$1"
    done
}

start() {
    "${container[@]}" run -d --name "bindhole-$1" --hostname "$1" \
        --network "${network}" --network-alias "$1" "${options[@]}" \
        -v "${src}":/src:ro,z "${image}" >/dev/null
    for _ in {1..120}; do # until systemd has started everything
        case "$(on "$1" systemctl is-system-running 2>/dev/null)" in
            running | degraded) break ;;
        esac
        sleep 0.5
    done
    on "$1" bash /src/installer/install.sh --yes >"${logs}/$1.log" 2>&1 || {
        cat "${logs}/$1.log"
        return 1
    }
}

# zone SERVER NAME ADDRESS: creates a zone with www and applies it.
zone() {
    local ns='{"name":"@","type":"NS","data":["ns"]}'
    local glue='{"name":"ns","type":"A","data":["192.0.2.53"]}'
    local www="{\"name\":\"www\",\"type\":\"A\",\"data\":[\"$3\"]}"
    api "$1" "POST zones" \
        "{\"name\":\"$2\",\"records\":[${ns},${glue},${www}]}" >/dev/null
    api "$1" "POST bind/reload" >/dev/null
}

# set_www SERVER ADDRESS: of example.test, and applies it.
set_www() {
    local records="[{\"name\":\"www\",\"type\":\"A\",\"data\":[\"$2\"]}]"
    api "$1" "POST zones/example.test/records:batch" \
        "{\"changes\":[{\"action\":\"upsert\",\"records\":${records}}]}" \
        >/dev/null
    api "$1" "POST bind/reload" >/dev/null
}

# join_cluster SERVER INVITER: with a new invitation.
join_cluster() {
    local invite
    invite="$(api "$2" "POST cluster/invite" '{}' | on "$2" jq -r .join)"
    accept "$1" "${invite}"
}

# accept SERVER INVITE: joins with it.
accept() {
    local url="https://$1:8443"
    local body="{\"join\":\"$2\",\"confirm\":true,\"url\":\"${url}\"}"
    api "$1" "POST cluster/membership" "${body}" >/dev/null
}

# login SERVER PASSWORD: the HTTP status of a login with it.
login() {
    on "$1" curl --silent --insecure --output /dev/null \
        --write-out '%{http_code}' --header 'Content-Type: application/json' \
        --data "{\"password\":\"$2\"}" https://localhost:8443/api/auth
}

# status_of SERVER: "ok" if bindhole cluster status finds nothing wrong.
status_of() {
    if on "$1" bindhole cluster status >/dev/null 2>&1; then
        echo ok
    fi
}

check_join() {
    local invite preview
    zone ns1 example.test 192.0.2.10
    zone ns2 example.test 192.0.2.99
    zone ns2 local.test 192.0.2.20
    invite="$(api ns1 "POST cluster/invite" '{}' | on ns1 jq -r .join)"
    preview="$(api ns2 "POST cluster/membership" "{\"join\":\"${invite}\"}")"
    preview="$(on ns2 jq -cj '.replaced, " ", .added' <<<"${preview}")"
    becomes '["example.test"] ["local.test"]' echo "${preview}"
    accept ns2 "${invite}"
    # The join string works once.
    refused ns3 "POST cluster/membership" \
        "{\"join\":\"${invite}\",\"confirm\":true}"
    # ns3 joins with the command, which shows what changes and asks.
    invite="$(on ns2 bindhole cluster invite | grep '^bindhole-join:')"
    on ns3 bindhole cluster join --yes --url https://ns3:8443 <<<"${invite}"
    agree example.test www.example.test 192.0.2.10
    agree local.test www.local.test 192.0.2.20
    becomes ok status_of ns1
    becomes 200 login ns3 "password of ns1"
    becomes 401 login ns2 "password of ns2"
}

check_changes() {
    set_www ns2 192.0.2.11
    agree example.test www.example.test 192.0.2.11
}

# check_lost_files: a server whose zone directory is empty, like that of a disk
# which is not mounted, deletes nothing on the others.
check_lost_files() {
    local dir
    dir="$(on ns2 bindholed --get bind.zone_dir)"
    on ns2 mv "${dir}" "${dir}.away"
    on ns2 mkdir "${dir}"
    api ns2 "POST bind/reload" >/dev/null
    becomes true field ns2 "GET cluster" '.problems | has("example.test")'
    sleep 5 # longer than a change takes to arrive
    becomes 192.0.2.11 answer_of ns1 www.example.test
    becomes 192.0.2.11 answer_of ns3 www.example.test
    on ns2 rmdir "${dir}"
    on ns2 mv "${dir}.away" "${dir}"
    api ns2 "POST bind/reload" >/dev/null
    agree example.test www.example.test 192.0.2.11
    becomes false field ns2 "GET cluster" '.problems | has("example.test")'
}

check_partition() {
    "${container[@]}" network disconnect "${network}" bindhole-ns3
    set_www ns1 192.0.2.12
    set_www ns3 192.0.2.33 # later, so it wins
    becomes 192.0.2.12 answer_of ns2 www.example.test
    becomes 192.0.2.33 answer_of ns3 www.example.test
    "${container[@]}" network connect --alias ns3 "${network}" bindhole-ns3
    agree example.test www.example.test 192.0.2.33
    local server lost
    lost='[.conflicts[] | select(.kind == "records") | .lost.data[0][0]]'
    for server in "${servers[@]}"; do
        becomes '["192.0.2.12"]' field "${server}" "GET cluster" "${lost}"
    done
    use_lost ns2
}

# use_lost SERVER: takes the records that lost there, for all servers.
use_lost() {
    local server id
    id="$(field "$1" "GET cluster" '.conflicts[] |
        select(.kind == "records") | .id')"
    api "$1" "POST cluster/conflicts/${id}/use" >/dev/null
    api "$1" "POST bind/reload" >/dev/null
    agree example.test www.example.test 192.0.2.12
    for server in "${servers[@]}"; do
        becomes '[]' field "${server}" "GET cluster" \
            '[.conflicts[] | select(.kind == "records")]'
    done
}

check_locks_and_zones() {
    api ns1 "POST zones/example.test/locks" \
        '{"name":"www","type":"A"}' >/dev/null
    becomes www field ns2 "GET zones/example.test/locks" '.locks[].name'
    refused ns2 "POST zones/example.test/records" \
        '{"name":"www","type":"A","data":["192.0.2.44"]}'
    api ns3 "DELETE zones/local.test" >/dev/null
    api ns3 "POST bind/reconfig" >/dev/null
    becomes 'zone_not_found' on ns1 bash -c \
        'bindholed --api "GET zones/local.test" | head -n 1 | jq -r .error.key'
    becomes '' answer_of ns2 www.local.test
}

check_removal() {
    on ns1 bindhole cluster remove ns3 --yes
    becomes true field ns3 "GET cluster" .removed
    if on ns3 bindhole cluster status; then
        echo "ns3 does not say that it was removed" >&2
        return 1
    fi
    api ns3 "POST zones/example.test/records" \
        '{"name":"extra","type":"A","data":["192.0.2.66"]}' >/dev/null
    api ns3 "POST bind/reload" >/dev/null
    sleep 5 # longer than a change takes to arrive
    becomes '' answer_of ns1 extra.example.test
    on ns2 bindhole cluster leave --yes
    becomes 1 field ns1 "GET cluster" '.members | length'
}

# check_purge: uninstall.sh --purge leaves the cluster before it deletes the
# zones.
check_purge() {
    api ns1 "DELETE zones/example.test/locks?name=www&type=A" >/dev/null
    join_cluster ns2 ns1
    becomes ok status_of ns2
    on ns2 bash /usr/lib/bindhole/uninstall.sh --purge --yes
    sleep 5 # longer than a change takes to arrive
    becomes 192.0.2.12 answer_of ns1 www.example.test
    becomes 1 field ns1 "GET cluster" '.members | length'
}

show_logs() {
    local server
    for server in "${servers[@]}"; do
        echo "==> the messages of bindholed on ${server}"
        on "${server}" journalctl --no-pager --unit bindholed \
            --unit bindholed-worker --unit bindholed-sync | tail -n 60 || true
        on "${server}" bindholed --api "GET cluster" </dev/null || true
    done
}

# finish: on a failure, the messages of the servers say why.
finish() {
    local code="$?"
    [[ "${code}" -eq 0 ]] || show_logs
    clean_up
    rm -rf "${logs:?}"
}

main() {
    local server password
    logs="$(mktemp -d)"
    "${container[@]}" build --build-arg BASE="${TEST_IMAGE}" -t "${image}" \
        "${src}/test/installer"
    clean_up # leftovers of a killed run
    trap finish EXIT
    "${container[@]}" network create "${network}" >/dev/null
    echo "==> installing bindhole on three servers"
    local installs=()
    for server in "${servers[@]}"; do
        start "${server}" &
        installs+=("$!")
    done
    for server in "${installs[@]}"; do
        wait "${server}"
    done
    for server in "${servers[@]}"; do
        password="password of ${server}"
        on "${server}" bindhole password <<<"${password}"
    done

    local step
    for step in join changes lost_files partition locks_and_zones removal purge; do
        echo "==> cluster: ${step//_/ }"
        "check_${step}"
    done
}

main "$@"
