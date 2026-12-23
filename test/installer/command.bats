#!/usr/bin/env bats
# Tests the bindhole command.
#
# shellcheck disable=SC2016 # what is in single quotes is meant for with_scripts

# shellcheck source=test/installer/helpers.bash
source "${BATS_TEST_DIRNAME}/helpers.bash"

setup_file() { reinstall; }

@test "It explains itself" {
    local arguments
    check 2 bindhole
    has "Usage: bindhole <command>"
    check 0 bindhole help
    has "Usage: bindhole <command>"
    for arguments in nonsense "reload example.com" "zones nonsense" "status --help"; do
        # shellcheck disable=SC2086
        check 2 bindhole ${arguments}
        has "There is no command \"bindhole ${arguments}\"."
    done
}

@test "The TAB key completes all commands that the help lists" {
    local command
    # shellcheck source=installer/advanced/bash-completion/bindhole.bash
    source /usr/local/share/bash-completion/completions/bindhole
    COMP_WORDS=(bindhole "") COMP_CWORD=1
    _bindhole
    for command in $(bindhole help | sed -nE 's/^  ([a-z]+) .*/\1/p'); do
        [[ " ${COMPREPLY[*]} " == *" ${command} "* ]]
    done
    COMP_WORDS=(bindhole re) COMP_CWORD=1
    _bindhole
    [[ "${COMPREPLY[*]}" == "reconfig reload restart" ]]
    COMP_WORDS=(bindhole zones "") COMP_CWORD=2
    _bindhole
    [[ "${COMPREPLY[*]}" == "list" ]]
    COMP_WORDS=(bindhole status "") COMP_CWORD=2
    _bindhole
    [[ -z "${COMPREPLY[*]}" ]]
}

@test "version works for all users" {
    check 0 sudo -u someone /usr/local/bin/bindhole version
    has "bindhole v0.0.0-test" "BIND 9."
}

@test "Users who are not root become root with sudo" {
    echo "someone ALL=(root) NOPASSWD: /usr/local/bin/bindhole" >/etc/sudoers.d/someone
    chmod 440 /etc/sudoers.d/someone
    check 0 sudo -u someone /usr/local/bin/bindhole status
    has "bindholed v0.0.0-test runs."
    check 0 sudo -u someone bash -c 'echo "correct horse" | /usr/local/bin/bindhole password'
    [[ "$(login "correct horse")" == 200 ]]
}

@test "The web UI runs without rights of root" {
    local pid
    pid="$(systemctl show --property MainPID --value bindholed)"
    [[ "$(stat -c %U "/proc/${pid}")" == bindhole-web ]]
    # Only to listen on a port below 1024.
    grep -qx $'CapEff:\t0000000000000400' "/proc/${pid}/status"
    grep -qx $'CapBnd:\t0000000000000400' "/proc/${pid}/status"
    [[ "$(stat -c '%U:%G %a' /run/bindhole/worker.sock)" == "root:bindhole-web 660" ]]
    check 1 sudo -u someone test -w /run/bindhole/worker.sock
    # What the worker checks logins against.
    check 1 sudo -u bindhole-web test -r /etc/bindhole/token
    check 1 sudo -u bindhole-web test -r /etc/bindhole/bindhole.conf
}

# The worker gives up most of root's rights, so what needs the others has to be tried.
@test "The worker keeps only the rights that it needs for zone files of other users" {
    local pid user file
    pid="$(systemctl show --property MainPID --value bindholed-worker)"
    [[ "$(stat -c %U "/proc/${pid}")" == root ]]
    # CHOWN, DAC_OVERRIDE and FOWNER
    grep -qx $'CapBnd:\t000000000000000b' "/proc/${pid}/status"

    create_zone owned.test
    file="$(bindholed --get bind.zone_dir)/owned.test.zone"
    if id -u bind &>/dev/null; then user=bind; else user=named; fi
    chown "${user}:${user}" "${file}"
    chmod 640 "${file}"
    api POST zones/owned.test/records '{"name": "host", "type": "A", "data": ["192.0.2.2"]}' >/dev/null
    [[ "$(stat -c '%U:%G %a' "${file}")" == "${user}:${user} 640" ]]
    api DELETE zones/owned.test >/dev/null
}

@test "zones list and status show the zones" {
    local zone_dir
    zone_dir="$(bindholed --get bind.zone_dir)"
    check 0 bindhole zones list
    has "There are no zones yet."
    check 0 bindhole status
    has "0 zones with 0 records"

    create_zone example.com
    check 0 bindhole zones list
    [[ "${#lines[@]}" -eq 2 ]]
    [[ "${lines[0]}" =~ ^\ +Zone\ +Records\ +Serial$ ]]
    [[ "${lines[1]}" =~ ^\ +example\.com\ +2\ +$(date -u +%Y%m%d)00$ ]]
    check 0 bindhole status
    has "bindholed v0.0.0-test runs. The web UI is at http://" "BIND 9." " runs since $(date +%Y-%m-%d)" \
        "1 zone with 2 records"

    echo '$INCLUDE other' >"${zone_dir}/broken.example.zone"
    check 0 bindhole zones list
    has "broken.example  bindhole cannot edit ${zone_dir}/broken.example.zone: line 1:" "example.com "
    check 0 bindhole status
    has "2 zones with 2 records" "bindhole cannot edit all of them."
    rm "${zone_dir}/broken.example.zone"
}

@test "reconfig, reload and restart let BIND read its files" {
    local before
    check 0 bindhole reconfig
    check 0 rndc zonestatus example.com
    has "nodes: 2"

    api POST zones/example.com/records '{"name": "www", "type": "A", "data": ["192.0.2.80"]}'
    check 0 bindhole reload
    check 0 rndc zonestatus example.com
    has "nodes: 3"

    before="$(systemctl show --property MainPID named)"
    check 0 bindhole restart
    [[ "$(systemctl show --property MainPID named)" != "${before}" ]]
    check 0 systemctl is-active named
}

@test "It tells if BIND cannot read its configuration" {
    local named_conf
    named_conf="$(bindholed --get bind.named_conf)"
    save "${named_conf}"
    echo "nonsense;" >>"${named_conf}"
    check 1 bindhole restart
    has "nonsense"
    check 0 systemctl is-active named
    check 1 bindhole reconfig
    check 1 bindhole status
    has "The last reload failed." "1 zone with 3 records"

    restore "${named_conf}"
    check 0 bindhole reconfig
    check 0 bindhole status
}

@test "It tells if BIND does not run" {
    systemctl stop named
    check 1 bindhole status
    has "bindholed v0.0.0-test runs." "bindhole cannot reach BIND:" "1 zone with 3 records"
    check 1 bindhole reload
    check 0 bindhole restart
    check 0 bindhole status
}

@test "It tells if bindholed does not run, and keeps the token" {
    systemctl stop bindholed
    check 1 bindhole status
    has "bindholed does not run." "systemctl status bindholed"
    rm -f /tmp/sent
    check 1 with_scripts 'curl() { touch /tmp/sent; }; api GET info'
    [[ ! -e /tmp/sent ]]

    systemctl start bindholed
    check 0 with_scripts 'curl() { touch /tmp/sent; printf "{}\n200"; }; api GET info'
    [[ -e /tmp/sent ]]
}

@test "Members of the group bindhole run status and zones list without sudo" {
    local socket=/run/bindhole/bindhole.sock
    [[ "$(stat -c '%U:%G %a' "${socket}")" == "root:bindhole 660" ]]
    # Without the rule of a test above, sudo cannot be what lets someone in.
    rm -f /etc/sudoers.d/someone
    check 1 sudo -u someone /usr/local/bin/bindholed --ask zones
    has "permission denied"

    usermod -aG bindhole someone
    check 1 sudo -u someone test -w /run/bindhole/worker.sock
    check 0 sudo -u someone /usr/local/bin/bindhole status
    has "bindholed v0.0.0-test runs." "BIND 9." "1 zone with 3 records"
    has_no "The web UI is at"
    check 0 sudo -u someone /usr/local/bin/bindhole zones list
    has "example.com"
    check 1 sudo -u someone /usr/local/bin/bindhole reload
    check 0 sudo -u someone /usr/local/bin/bindholed --ask config/named
    has "404 page not found"
}

@test "Members are told why they get no answer through the socket" {
    local socket=/run/bindhole/bindhole.sock
    chmod 600 "${socket}"
    check 1 sudo -u someone /usr/local/bin/bindhole status
    has "bindholed does not answer at ${socket}:" "permission denied"

    # bindholed runs but has no socket, so only sudo can help.
    rm "${socket}"
    check 1 sudo -u someone /usr/local/bin/bindhole status
    has "sudo:"

    systemctl stop bindholed
    check 1 sudo -u someone /usr/local/bin/bindhole status
    has "bindholed does not run."
    systemctl start bindholed
    forget_starts
    gpasswd -d someone bindhole
}

@test "bindholed works again after its worker has failed" {
    local old new
    old="$(systemctl show --property MainPID --value bindholed-worker)"
    systemctl kill --signal KILL bindholed-worker
    for _ in {1..100}; do # until systemd has started it again, after RestartSec
        new="$(systemctl show --property MainPID --value bindholed-worker)"
        [[ "${new}" != 0 && "${new}" != "${old}" ]] && systemctl is-active --quiet bindholed &&
            break
        sleep 0.2
    done
    check 0 bindhole status
    has "bindholed v0.0.0-test runs." "BIND 9."
    forget_starts
}

@test "password takes a password from a pipe" {
    local password='quote " backslash \ dollar $HOME space  ümlaut'
    check 1 bash -c 'echo short | bindhole password'
    has "at least 8 characters"
    check 1 bash -c 'bindhole password </dev/null'

    check 0 bash -c 'printf "%s\n" "$1" | bindhole password' - "${password}"
    [[ "$(login "${password}")" == 200 ]]
    check 0 bash -c 'printf "%s" "$1" | bindhole password' - "no newline at the end"
    [[ "$(login "no newline at the end")" == 200 ]]
    [[ "$(login "${password}")" == 401 ]]
}

@test "password asks for a password on a terminal" {
    check 1 on_terminal "bindhole password" "New password" "battery staple" "The same again" "correct horse"
    has "The two passwords are not the same."
    check 2 on_terminal "bindhole password" "New password" ""
    has "The password stays as it is."
    [[ "$(login "no newline at the end")" == 200 ]]

    check 0 on_terminal "bindhole password" "New password" "battery staple" "The same again" "battery staple"
    has "The password is set."
    has_no "battery staple"
    [[ "$(login "battery staple")" == 200 ]]
}

@test "The answers to a terminal are in no arguments, where all users can see them" {
    expect() {
        printf "%s\n" "$@" >"${BATS_TEST_TMPDIR}/arguments"
        cat >"${BATS_TEST_TMPDIR}/answers"
    }
    on_terminal "bindhole password" "New password" "correct horse"
    run cat "${BATS_TEST_TMPDIR}/arguments"
    has "New password"
    has_no "correct horse"
    [[ "$(<"${BATS_TEST_TMPDIR}/answers")" == "correct horse" ]]
}

@test "The token and the password are in no command line, where all users can see them" {
    local token
    token="$(</etc/bindhole/token)"
    check 0 with_scripts '
        curl() {
            printf "%s\n" "$@" >/tmp/arguments
            cat >/tmp/body
            for argument in "$@"; do
                if [[ "${argument}" == @/dev/fd/* ]]; then cat "${argument#@}" >/tmp/header; fi
            done
            printf "\n204"
        }
        change_password <<<"correct horse"'
    [[ "$(</tmp/header)" == "Authorization: Bearer ${token}" ]]
    [[ "$(jq -r .password /tmp/body)" == "correct horse" ]]
    run cat /tmp/arguments
    has "/api/auth/password"
    has_no "${token}" "correct horse"
}

@test "Texts from zone files cannot control the terminal" {
    check 0 with_scripts '
        curl() { printf "%s\n200" "{\"zones\": [{\"name\": \"a.example\", \"error\": \"red \\u001b[31m, up \\u009b1A\"}]}"; }
        list_zones'
    has "a.example  red  [31m, up  1A"
    check 1 with_scripts '
        curl() { printf "%s\n409" "{\"error\": {\"message\": \"red \\u001b[31m, up \\u009b1A\"}}"; }
        list_zones'
    has "red  [31m, up  1A"
}

@test "It knows the addresses of bindholed" {
    local listen api web
    while read -r listen api web; do
        check 0 with_scripts '
            address="$1"
            setting() { echo "${address}"; }
            ip() { echo "2: eth0    inet 192.0.2.7/24 brd 192.0.2.255 scope global eth0"; }
            echo "$(api_url) $(web_url)"' "${listen}"
        [[ "${output}" == "${api} ${web}" ]]
    done <<'TABLE'
0.0.0.0:8080      http://127.0.0.1:8080    http://192.0.2.7:8080
:8080             http://127.0.0.1:8080    http://192.0.2.7:8080
[::]:8080         http://[::1]:8080        http://192.0.2.7:8080
127.0.0.1:8088    http://127.0.0.1:8088    http://127.0.0.1:8088
[::1]:8080        http://[::1]:8080        http://[::1]:8080
192.0.2.8:80      http://192.0.2.8:80      http://192.0.2.8:80
TABLE
    check 0 with_scripts 'setting() { echo ":8080"; }; ip() { return 1; }; HOSTNAME=ns1; web_url'
    [[ "${output}" == "http://ns1:8080" ]]
    check 0 with_scripts '
        setting() { case "$1" in listen) echo "[::]:80" ;; tls) echo true ;; tls_port) echo 443 ;; esac; }
        ip() { return 1; }
        HOSTNAME=ns1
        echo "$(api_url) $(web_url)"'
    [[ "${output}" == "https://[::1]:443 https://ns1:443" ]]
}

# The token only works from the server itself, which is more than 127.0.0.1.
@test "bindhole works when listen is an address of the server" {
    local config=/etc/bindhole/bindhole.conf address
    # Not with awk, which not every image has.
    read -r _ _ _ address _ < <(ip -4 -oneline address show scope global)
    address="${address%/*}"
    [[ -n "${address}" ]]
    save "${config}"
    sed -i "s|^listen = .*|listen = \"${address}:8080\"|" "${config}"
    systemctl restart bindholed

    run bindhole zones list
    restore "${config}"
    systemctl restart bindholed
    [[ "${status}" -eq 0 ]]
}

# systemd would also stop named-checkzone at once, and give Fedora's stops only 45s.
@test "A stop lets a running change finish" {
    local config=/etc/bindhole/bindhole.conf request answered=0
    [[ "$(systemctl show --property TimeoutStopUSec --value bindholed)" == "1min 30s" ]]
    [[ "$(systemctl show --property TimeoutStopUSec --value bindholed-worker)" == "1min 30s" ]]

    save "${config}"
    # Not in /tmp, which the worker has for itself.
    printf '#!/bin/sh\ntouch /run/checking\nsleep 3\nexec %s "$@"\n' "$(bindholed --get bind.checkzone)" \
        >/usr/local/bin/slow-checkzone
    chmod 755 /usr/local/bin/slow-checkzone
    sed -i 's|^\[bind\]$|&\ncheckzone = "/usr/local/bin/slow-checkzone"|' "${config}"
    systemctl restart bindholed
    rm -f /run/checking

    api POST zones/example.com/records '{"name": "slow", "type": "A", "data": ["192.0.2.81"]}' >/dev/null 3>&- &
    request=$!
    for _ in {1..100}; do # until bindholed checks the zone
        [[ ! -e /run/checking ]] || break
        sleep 0.1
    done
    [[ -e /run/checking ]]
    systemctl stop bindholed
    wait "${request}" || answered=$?
    restore "${config}"
    rm /usr/local/bin/slow-checkzone
    systemctl start bindholed

    [[ "${answered}" -eq 0 ]]
    grep -qw slow "$(bindholed --get bind.zone_dir)/example.com.zone"
}
