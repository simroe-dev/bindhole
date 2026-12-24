#!/usr/bin/env bats
# Changes zones and options from another machine, like the web UI does, and asks BIND for
# the result. Each test goes on with the server as the one before has left it. run-e2e.sh
# prepares the server and passes SERVER and PASSWORD.

# bats runs each test on its own, like a reloaded page: the CSRF token has to be fetched.
setup() { csrf="$(api 200 GET auth/session | jq -r '.session.csrf // empty')"; }

load() {
    local path="$1"
    shift
    curl --silent --show-error --max-time 30 "$@" "http://${SERVER}:8080${path}"
}

# api STATUS METHOD PATH [JSON]: prints the answer, and fails on another status.
api() {
    local answer status body=()
    if [[ "$#" -gt 3 ]]; then
        body=(--header "Content-Type: application/json" --data-binary "$4")
    fi
    answer="$(curl --silent --show-error --max-time 120 --request "$2" "${body[@]}" \
        --cookie /tmp/cookies --cookie-jar /tmp/cookies --header "X-CSRF-Token: ${csrf:-}" \
        --write-out '%{http_code}' "http://${SERVER}:8080/api/$3")"
    status="${answer: -3}"
    answer="${answer%"${status}"}"
    if [[ "${status}" != "$1" ]]; then
        printf 'The status of %s %s is %s, not %s:\n%s' "$2" "$3" "${status}" "$1" "${answer}" >&2
        return 1
    fi
    printf '%s' "${answer}"
}

# ask NAME [TYPE] [OPTION]...: the records of BIND's answer, in a fixed order.
ask() { query +answer "$@" | tr -s '\t ' ' ' | sort; }

# verdict NAME [TYPE] [OPTION]...: the status and flags, like "NOERROR qr aa".
verdict() {
    query +comments "$@" |
        sed -nE 's/.* status: ([A-Z]+),.*/\1/p; s/^;; flags: ([a-z ]*);.*/\1/p' | paste -sd ' '
}

query() { dig "@${SERVER}" +time=2 +tries=1 +norecurse +noall "$@"; }

# becomes TEXT COMMAND...: waits for that output, as BIND loads zones in the background.
becomes() {
    local text="$1" output
    shift
    for _ in {1..20}; do
        output="$("$@" 2>&1)" || true
        if [[ "${output}" == "${text}" ]]; then
            return
        fi
        sleep 0.5
    done
    printf 'The output of "%s" is:\n%s\nIt should be:\n%s\n' "$*" "${output}" "${text}"
    return 1
}

@test "The web UI loads" {
    local page path types=""
    page="$(load / --fail)"
    while read -r path; do
        types+="$(load "${path}" --fail --output /dev/null --write-out '%{content_type}') "
    done < <(grep -oE '(href|src)="/[^"]+"' <<<"${page}" | cut -d '"' -f 2)
    # Browsers refuse scripts and styles that are sent as something else.
    [[ "${types}" == *javascript* && "${types}" == *text/css* && "${types}" == *image/svg+xml* ]]

    [[ "$(load /zones/example.test --header "Accept: text/html")" == "${page}" ]]
    [[ "$(load / --head)" == *"Content-Security-Policy: default-src 'self';"* ]]
}

@test "Nobody gets in without the password" {
    api 401 GET zones
    api 401 POST bind/reload
    api 401 POST auth '{"password": "a wrong one"}'
    api 401 GET zones
}

@test "The API token does not work from another machine" {
    local answer
    # Refused before the token is compared, so any token shows it.
    answer="$(curl --silent --show-error --max-time 30 --header "Authorization: Bearer guess" \
        --write-out ' %{http_code}' "http://${SERVER}:8080/api/info")"
    [[ "${answer}" == *'"token_not_local"'*' 403' ]]
}

@test "The password opens a session" {
    api 200 POST auth "$(jq -n --arg password "${PASSWORD}" '$ARGS.named')"
    [[ "$(api 200 GET info | jq .named.reachable)" == true ]]
    # The cookie alone is not enough for a change.
    [[ "$(api 403 POST bind/reload)" == *X-CSRF-Token* ]]
}

@test "BIND answers other machines" {
    api 200 PUT config/named '{"options": {
        "listen-on": {"port": null, "addresses": ["any"]},
        "listen-on-v6": {"port": null, "addresses": ["any"]},
        "allow-query": ["any"],
        "recursion": false}}'
    api 204 POST bind/reconfig
    becomes "REFUSED qr" verdict example.test SOA
}

@test "BIND serves a new zone" {
    api 201 POST zones '{"name": "example.test", "records": [
        {"name": "@", "type": "NS", "data": ["ns1"]},
        {"name": "ns1", "type": "A", "data": ["10.9.8.1"]}]}'
    api 204 POST bind/reconfig
    becomes "NOERROR qr aa" verdict example.test SOA
    becomes "example.test. 3600 IN NS ns1.example.test." ask example.test NS
}

@test "BIND serves a new record" {
    api 201 POST zones/example.test/records '{"name": "host", "type": "A", "data": ["10.9.8.7"]}'
    api 204 POST bind/reload
    becomes "10.9.8.7" ask host.example.test A +short
}

# transfer ZONE: all records but the SOA, whose serial differs from run to run.
transfer() { ask "$1" AXFR | grep -v ' SOA '; }

@test "BIND keeps its zones, version and host name to itself until told otherwise" {
    [[ "$(api 200 GET config/named | jq -c '.options | [."allow-transfer", .version, .hostname]')" == \
        '[["none"],"none","none"]' ]]
    becomes "; Transfer failed." transfer example.test
    # Only one query each, as BIND limits how often it answers these.
    local name
    for name in version.bind hostname.bind authors.bind; do
        [[ -z "$(ask "${name}" TXT CH +short)" ]]
    done

    api 200 PUT config/named '{"options": {"allow-transfer": ["any"], "version": "e2e"}}'
    api 204 POST bind/reconfig
    becomes '"e2e"' ask version.bind TXT CH +short
    [[ "$(transfer example.test)" == *10.9.8.7* ]]

    # Removing it closes it again.
    api 200 PUT config/named '{"options": {"version": null}}'
    api 204 POST bind/reconfig
    becomes "" ask version.bind TXT CH +short
}

@test "BIND serves records of all types" {
    local record
    while read -r record; do
        api 201 POST zones/example.test/records "${record}"
    done <<'RECORDS'
{"name": "host", "type": "AAAA", "data": ["2001:db8::7"], "ttl": 300}
{"name": "www", "type": "CNAME", "data": ["host"]}
{"name": "@", "type": "MX", "data": ["10", "host"]}
{"name": "@", "type": "TXT", "data": ["v=spf1 mx -all; \"quotes\" and \\", "für alle"]}
{"name": "sub", "type": "NS", "data": ["ns.example.net."]}
{"name": "_sip._tcp", "type": "SRV", "data": ["1", "2", "5060", "host"]}
{"name": "@", "type": "CAA", "data": ["0", "issue", "ca.example.net"]}
{"name": "@", "type": "HTTPS", "data": ["1", ".", "alpn=h2,h3", "port=443"]}
{"name": "_dns", "type": "SVCB", "data": ["1", "ns1", "alpn=dot"]}
{"name": "_443._tcp.host", "type": "TLSA", "data": ["3", "1", "1", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"]}
{"name": "host", "type": "SSHFP", "data": ["4", "2", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"]}
{"name": "sub", "type": "DS", "data": ["12345", "13", "2", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"]}
{"name": "@", "type": "NAPTR", "data": ["100", "10", "U", "E2U+sip", "!^(.*)$!sip:\\1@example.test!", "."]}
RECORDS
    api 204 POST bind/reload
    cat >/tmp/zone <<'ZONE'
_443._tcp.host.example.test. 3600 IN TLSA 3 1 1 0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF01234567 89ABCDEF
_dns.example.test. 3600 IN SVCB 1 ns1.example.test. alpn="dot"
_sip._tcp.example.test. 3600 IN SRV 1 2 5060 host.example.test.
example.test. 3600 IN CAA 0 issue "ca.example.net"
example.test. 3600 IN HTTPS 1 . alpn="h2,h3" port=443
example.test. 3600 IN MX 10 host.example.test.
example.test. 3600 IN NAPTR 100 10 "U" "E2U+sip" "!^(.*)$!sip:\\1@example.test!" .
example.test. 3600 IN NS ns1.example.test.
example.test. 3600 IN TXT "v=spf1 mx -all; \"quotes\" and \\" "f\195\188r alle"
host.example.test. 300 IN AAAA 2001:db8::7
host.example.test. 3600 IN A 10.9.8.7
host.example.test. 3600 IN SSHFP 4 2 0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF01234567 89ABCDEF
ns1.example.test. 3600 IN A 10.9.8.1
sub.example.test. 3600 IN DS 12345 13 2 0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF01234567 89ABCDEF
sub.example.test. 3600 IN NS ns.example.net.
www.example.test. 3600 IN CNAME host.example.test.
ZONE
    becomes "$(</tmp/zone)" transfer example.test
}

@test "BIND serves the same zone from an exported file" {
    local file
    file="$(api 200 GET zones/example.test/file)"
    api 201 POST zones "$(jq -n --arg file "${file}" '{name: "copy.test", $file}')"
    api 204 POST bind/reconfig
    becomes "$(transfer example.test | sed 's/example\.test\./copy.test./g' | sort)" \
        transfer copy.test
    api 204 DELETE zones/copy.test
    api 204 POST bind/reconfig
}

@test "BIND serves a zone from a file that someone wrote by hand" {
    cat >/tmp/file <<'FILE'
$ORIGIN imported.test.
$TTL 5m
@   IN SOA ns1.imported.test. admin.imported.test. (
        7 ; serial
        2h 15m 2w 5m )
    IN NS ns1
ns1 IN A 10.9.8.1
mail 60 IN A 10.9.8.25 ; the mail server
@   IN MX 10 mail.imported.test.
FILE
    api 201 POST zones "$(jq -n --rawfile file /tmp/file '{name: "imported.test", $file}')"
    api 204 POST bind/reconfig
    becomes "imported.test. 300 IN MX 10 mail.imported.test." ask imported.test MX
    becomes "mail.imported.test. 60 IN A 10.9.8.25" ask mail.imported.test A
    # Secondary servers go by the serial, so it goes on from the file's.
    [[ "$(ask imported.test SOA +short | cut -d ' ' -f 3)" -gt 7 ]]
    api 204 DELETE zones/imported.test
    api 204 POST bind/reconfig
}

@test "BIND serves a reverse zone" {
    api 201 POST zones '{"name": "8.9.10.in-addr.arpa", "soa": {"rname": "hostmaster.example.test."}, "records": [
        {"name": "@", "type": "NS", "data": ["ns1.example.test."]},
        {"name": "7", "type": "PTR", "data": ["host.example.test."]}]}'
    api 204 POST bind/reconfig
    becomes "7.8.9.10.in-addr.arpa. 3600 IN PTR host.example.test." ask -x 10.9.8.7
}

serial() { ask example.test SOA +short | cut -d ' ' -f 3; }

newest_version() { api 200 GET zones/example.test/history | jq -r '.versions[0].id'; }

@test "BIND serves a zone as it was after a restore" {
    local before
    api 201 POST zones/example.test/records '{"name": "gone", "type": "A", "data": ["10.9.8.9"]}'
    api 204 POST bind/reload
    becomes "10.9.8.9" ask gone.example.test A +short
    before="$(serial)"

    # The newest version is the zone from before the record was added.
    api 200 POST "zones/example.test/history/$(newest_version)/restore"
    api 204 POST bind/reload
    becomes "NXDOMAIN qr aa" verdict gone.example.test A
    [[ "$(serial)" -gt "${before}" ]]
}

record_id() { api 200 GET "zones/example.test/records?name=$1&type=$2" | jq -r '.records[0].id'; }

@test "BIND serves changes of records" {
    api 204 DELETE "zones/example.test/records/$(record_id www CNAME)"
    api 200 PUT "zones/example.test/records/$(record_id host A)" '{"name": "host", "type": "A", "data": ["10.9.8.8"], "ttl": 60}'
    api 204 POST bind/reload
    becomes "host.example.test. 60 IN A 10.9.8.8" ask host.example.test A
    becomes "NXDOMAIN qr aa" verdict www.example.test A
}

@test "Locked records stay as they are" {
    local id
    id="$(record_id host A)"
    api 201 POST zones/example.test/locks '{"name": "host", "type": "A", "comment": "the web server"}'
    [[ "$(api 409 DELETE "zones/example.test/records/${id}")" == *"the web server"* ]]
    api 409 DELETE zones/example.test
    [[ "$(record_id host A)" == "${id}" ]]
    api 204 DELETE 'zones/example.test/locks?name=host&type=A'
}

@test "BIND serves a batch of changes" {
    local before changes
    api 200 POST zones/example.test/records:batch '{"changes": [
        {"action": "create", "record": {"name": "shop", "type": "A", "data": ["10.9.8.21"]}},
        {"action": "upsert", "records": [
            {"name": "pool", "type": "A", "data": ["10.9.8.31"]},
            {"name": "pool", "type": "A", "data": ["10.9.8.32"]}]}]}'
    api 204 POST bind/reload
    becomes $'10.9.8.31\n10.9.8.32' ask pool.example.test A +short
    before="$(serial)"

    # A CNAME takes the place of an A record. named does not load a zone that has both.
    changes="$(jq -n --arg id "$(record_id shop A)" '{changes: [
        {action: "create", record: {name: "shop", type: "CNAME", data: ["host"]}},
        {action: "delete", id: $id}]}')"
    api 200 POST zones/example.test/records:batch "${changes}"
    api 204 POST bind/reload
    becomes "shop.example.test. 3600 IN CNAME host.example.test." ask shop.example.test CNAME
    [[ "$(serial)" -gt "${before}" ]]

    # Without the delete, named-checkzone refuses the whole batch.
    [[ "$(api 422 POST zones/example.test/records:batch '{"changes": [
        {"action": "create", "record": {"name": "new", "type": "A", "data": ["10.9.8.22"]}},
        {"action": "create", "record": {"name": "pool", "type": "CNAME", "data": ["host"]}}]}')" == *CNAME* ]]
    [[ "$(api 200 GET "zones/example.test/records?name=new")" == '{"records":[]}' ]]
}

@test "A wrong record changes nothing" {
    local zone records
    zone="$(api 200 GET zones/example.test)"
    records="$(api 200 GET zones/example.test/records)"
    api 400 POST zones/example.test/records '{"name": "bad", "type": "A", "data": ["10.9.8.777"]}'
    # Here it takes named-checkzone to find the mistake: ns2 has no address.
    [[ "$(api 422 POST zones/example.test/records '{"name": "@", "type": "NS", "data": ["ns2"]}')" == *ns2.example.test* ]]

    [[ "$(api 200 GET zones/example.test)" == "${zone}" ]]
    [[ "$(api 200 GET zones/example.test/records)" == "${records}" ]]
}

@test "BIND follows its options" {
    api 200 PUT config/named '{"options": {"version": "no version", "recursion": true, "allow-transfer": ["none"]}}'
    api 204 POST bind/reconfig
    becomes '"no version"' ask version.bind TXT CH +short
    becomes "NOERROR qr aa rd ra" verdict example.test SOA +recurse
    becomes "; Transfer failed." transfer example.test

    api 200 PUT config/named '{"options": {"version": null, "recursion": false, "allow-query": ["127.0.0.1"]}}'
    api 204 POST bind/reconfig
    becomes "REFUSED qr" verdict example.test SOA

    api 200 PUT config/named '{"options": {"allow-query": ["any"]}}'
    api 204 POST bind/reconfig
    becomes "NOERROR qr aa rd" verdict example.test SOA +recurse
}

@test "A wrong option changes nothing" {
    local options
    options="$(api 200 GET config/named)"
    # It takes named-checkconf to find out that there is no access control list "friends".
    [[ "$(api 422 PUT config/named '{"options": {"recursion": true, "allow-query": ["friends"]}}')" == *friends* ]]
    [[ "$(api 200 GET config/named)" == "${options}" ]]
}

# answer NAME TYPE: what bindholed gets when it asks BIND on its own server.
answer() { api 200 GET "zones/example.test/answer?name=$1&type=$2"; }

# data NAME TYPE: the data of the records in that answer.
data() { answer "$@" | jq -r '.records[].data'; }

@test "bindhole shows what BIND answers right now" {
    api 201 POST zones/example.test/records '{"name": "test", "type": "A", "data": ["10.9.8.51"]}'
    # Saved, but not applied yet.
    [[ "$(answer test A | jq -r '.status')" == NXDOMAIN ]]
    api 204 POST bind/reload
    becomes 10.9.8.51 data test A
    [[ "$(answer test A | jq -c '[.status, .authoritative]')" == '["NOERROR",true]' ]]
    # A delegation is answered with a referral.
    [[ "$(answer www.sub A | jq -c '[.authoritative, .authority[].type]')" == '[false,"NS"]' ]]
    api 204 DELETE "zones/example.test/records/$(record_id test A)"
    api 204 POST bind/reload
}

# limited: how many of eight queries for the same record get no full answer.
limited() {
    local i count=0
    for ((i = 0; i < 8; i++)); do
        [[ "$(verdict host.example.test A +ignore)" == "NOERROR qr aa" ]] || count=$((count + 1))
    done
    echo "${count}"
}

@test "BIND limits repeated answers when told to" {
    api 200 PUT config/named '{"options": {"rate-limit": {"responses_per_second": 1}}}'
    api 204 POST bind/reconfig
    [[ "$(limited)" -gt 0 ]]
    # bindhole asks over TCP, which the limit leaves alone.
    [[ "$(data host A)" == 10.9.8.8 ]]
    api 200 PUT config/named '{"options": {"rate-limit": null}}'
    api 204 POST bind/reconfig
    becomes 0 limited
}

@test "BIND has everything again after a restart" {
    local before after
    before="$(api 200 GET bind/status | jq .boot_time)"
    api 204 POST bind/restart
    # The web UI asks right after a restart, so BIND has to be reachable by then.
    after="$(api 200 GET bind/status)"
    [[ "$(jq .reachable <<<"${after}")" == true ]]
    [[ "$(jq .boot_time <<<"${after}")" != "${before}" ]]
    becomes "10.9.8.8" ask host.example.test A +short
    becomes "host.example.test." ask -x 10.9.8.7 +short
}

@test "BIND does not serve deleted zones" {
    # run-e2e.sh looks for this address in the backups: only the deletion's has it.
    api 201 POST zones/example.test/records '{"name": "last", "type": "A", "data": ["10.9.8.99"]}'
    api 204 DELETE zones/example.test
    api 204 DELETE zones/8.9.10.in-addr.arpa
    api 204 POST bind/reconfig
    becomes "REFUSED qr" verdict host.example.test A
    becomes "REFUSED qr" verdict -x 10.9.8.7
    [[ "$(api 200 GET zones)" == '{"zones":[]}' ]]
}

@test "BIND serves a deleted zone again after a restore" {
    [[ "$(api 200 GET deleted-zones)" == *'"example.test"'* ]]
    api 200 POST "zones/example.test/history/$(newest_version)/restore"
    api 204 POST bind/reload
    becomes "10.9.8.8" ask host.example.test A +short
    becomes "NXDOMAIN qr aa" verdict gone.example.test A
}

# count FILTER: what jq finds in the statistics.
count() { api 200 GET statistics | jq -r "$1"; }

# logged ZONE: the newest query of the zone in the log, like "a.test A".
logged() {
    api 200 GET "querylog?zone=$1" | jq -r '.queries[0] | "\(.name) \(.type)"'
}

@test "BIND counts the queries of each zone" {
    api 204 PUT statistics '{"enabled": true}'
    becomes "10.9.8.8" ask host.example.test A +short
    becomes "NXDOMAIN qr aa" verdict nothing.example.test A
    becomes true count '.zones["example.test"] |
        .queries >= 2 and .nxdomain >= 1'

    api 201 POST zones '{"name": "new.test", "records": [
        {"name": "@", "type": "NS", "data": ["ns1"]},
        {"name": "ns1", "type": "A", "data": ["10.9.8.1"]}]}'
    api 204 POST bind/reconfig
    becomes "NOERROR qr aa" verdict new.test SOA
    becomes true count '.zones["new.test"].queries >= 1'
    api 204 DELETE zones/new.test
    api 204 POST bind/reconfig

    api 204 PUT statistics '{"enabled": false}'
    [[ "$(count .enabled)" == false ]]
}

@test "BIND logs queries once the query log is on" {
    [[ "$(api 200 GET querylog | jq .enabled)" == false ]]
    api 204 PUT querylog '{"enabled": true}'
    # Some resolvers mix the case of the names that they ask for.
    becomes "10.9.8.8" ask HOST.Example.test A +short
    becomes "HOST.Example.test A" logged example.test

    # named reads the option only when it starts, so this shows that it is kept.
    api 204 POST bind/restart
    [[ "$(api 200 GET querylog | jq .enabled)" == true ]]
    becomes "10.9.8.8" ask host.example.test A +short
    ask host.example.test AAAA +short
    becomes "host.example.test AAAA" logged example.test

    api 204 PUT querylog '{"enabled": false}'
    [[ "$(api 200 GET querylog | jq .enabled)" == false ]]
}

@test "A new zone gets the defaults for new zones" {
    api 200 PUT zone-defaults '{"name_servers": ["ns1.example.test."],
        "rname": "admin.example.test.", "default_ttl": 600}'
    api 201 POST zones '{"name": "defaults.test"}'
    api 204 POST bind/reconfig
    becomes "defaults.test. 600 IN NS ns1.example.test." ask defaults.test NS
    [[ "$(ask defaults.test SOA +short)" == "ns1.example.test. admin.example.test. "* ]]
    api 204 DELETE zones/defaults.test
    api 204 POST bind/reconfig
    api 200 PUT zone-defaults '{"name_servers": [], "rname": "", "default_ttl": 3600}'
}

@test "bindhole stops changes that would break names in use" {
    local web cname
    api 201 POST zones/example.test/records '{"name": "web", "type": "A", "data": ["10.9.8.61"]}'
    api 201 POST zones/example.test/records '{"name": "alias", "type": "CNAME", "data": ["web"]}'
    web="zones/example.test/records/$(record_id web A)"
    [[ "$(api 409 DELETE "${web}")" == *"alias CNAME web"* ]]
    cname="zones/example.test/records/$(record_id alias CNAME)"
    api 204 DELETE "${cname}"

    # Then the query log shows that this machine, not the server, asks for it.
    api 204 PUT querylog '{"enabled": true}'
    api 204 POST bind/reload
    becomes 10.9.8.61 ask web.example.test A +short
    becomes "web.example.test A" logged example.test
    [[ "$(api 409 DELETE "${web}")" == *"still ask for what would go: web A ("* ]]
    api 204 DELETE "${web}?ignore_guardrails=true"
    api 204 PUT querylog '{"enabled": false}'
    api 204 POST bind/reload
}

@test "The session ends" {
    api 204 DELETE auth
    api 401 GET zones
}
