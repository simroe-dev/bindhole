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
    COMP_WORDS=(bindhole update "") COMP_CWORD=2
    _bindhole
    [[ " ${COMPREPLY[*]} " == *" --system-ports "* ]]
    COMP_WORDS=(bindhole status "") COMP_CWORD=2
    _bindhole
    [[ -z "${COMPREPLY[*]}" ]]
    COMP_WORDS=(bindhole cluster "") COMP_CWORD=2
    _bindhole
    [[ "${COMPREPLY[*]}" == "invite join leave remove status" ]]
    COMP_WORDS=(bindhole cluster join "") COMP_CWORD=3
    _bindhole
    [[ "${COMPREPLY[*]}" == "--url --yes" ]]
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
    grep -qx $'CapEff:\t0000000000000000' "/proc/${pid}/status"
    grep -qx $'CapBnd:\t0000000000000000' "/proc/${pid}/status"
    [[ "$(stat -c '%U:%G %a' /run/bindhole/worker.sock)" == "root:bindhole-web 660" ]]
    check 1 sudo -u someone test -w /run/bindhole/worker.sock
    # Nor may it give orders to the helper.
    [[ "$(stat -c '%U %a' /run/bindhole/helper.sock)" == "root 600" ]]
    check 1 sudo -u bindhole-web test -w /run/bindhole/helper.sock
    # What the worker checks logins against.
    check 1 sudo -u bindhole-web test -r /etc/bindhole/token
    check 1 sudo -u bindhole-web test -r /etc/bindhole/bindhole.conf
}

@test "The sync process has no rights but to send" {
    local pid
    pid="$(systemctl show --property MainPID --value bindholed-sync)"
    [[ "$(stat -c %U "/proc/${pid}")" == bindhole-sync ]]
    grep -qx $'CapEff:\t0000000000000000' "/proc/${pid}/status"
    grep -qx $'CapBnd:\t0000000000000000' "/proc/${pid}/status"
    [[ "$(stat -c '%U:%G %a' /run/bindhole/sync.sock)" == "root:bindhole-sync 660" ]]
    check 1 sudo -u bindhole-web test -w /run/bindhole/sync.sock
    check 1 sudo -u bindhole-sync test -w /run/bindhole/worker.sock
    check 1 sudo -u bindhole-sync test -w /run/bindhole/helper.sock
    check 1 sudo -u bindhole-sync test -r /etc/bindhole/token
    check 1 sudo -u bindhole-sync test -r /etc/bindhole/bindhole.conf
    # Without a cluster, the worker has nothing to send, and the sync process waits.
    journalctl --sync
    check 0 journalctl --unit bindholed-sync --output cat
    has_no "cannot ask the worker"
}

# The worker gives up most of root's rights, so what needs the others has to be tried.
@test "The worker keeps only the rights that it needs for zone files of other users" {
    local pid user file
    pid="$(systemctl show --property MainPID --value bindholed-worker)"
    [[ "$(stat -c %U "/proc/${pid}")" == root ]]
    # CHOWN, DAC_OVERRIDE, FOWNER, KILL, SETGID and SETUID
    grep -qx $'CapBnd:\t00000000000000eb' "/proc/${pid}/status"

    create_zone owned.test
    file="$(bindholed --get bind.zone_dir)/owned.test.zone"
    if id -u bind &>/dev/null; then user=bind; else user=named; fi
    chown "${user}:${user}" "${file}"
    chmod 640 "${file}"
    api POST zones/owned.test/records '{"name": "host", "type": "A", "data": ["192.0.2.2"]}' >/dev/null
    [[ "$(stat -c '%U:%G %a' "${file}")" == "${user}:${user} 640" ]]
    api DELETE zones/owned.test >/dev/null
}

@test "The worker cannot become root of the whole system" {
    local secrets=(/etc/ssh/stand-in_key /etc/ssl/private/stand-in.key
        /etc/pki/tls/private/stand-in.key)
    # Stand-ins for services of root that take orders on a socket, as snapd does, and for keys.
    printf '[Socket]\nListenStream=/run/snapd.socket\n' >/etc/systemd/system/stand-in.socket
    printf '[Service]\nExecStart=/bin/true\n' >/etc/systemd/system/stand-in.service
    systemctl daemon-reload
    systemctl start stand-in.socket
    mkdir -p /etc/ssh /etc/ssl/private /etc/pki/tls/private /var/lib/lxd
    echo secret | tee "${secrets[@]}" >/dev/null
    touch /var/lib/lxd/unix.socket # a file, as SELinux lets systemd make no socket there
    # shellcheck disable=SC2016
    check 0 in_worker '
        for place in /etc /etc/systemd/system /etc/bindhole /usr/local/bin /root /var/spool /run; do
            touch "${place}/from-worker" && echo "It writes to ${place}."
        done
        find / -type s ! -path "/proc/*" 2>/dev/null |
            grep -vxE "/run/(bindhole/[a-z]+\.sock|systemd/notify|systemd/resolve/io\.systemd\..*)" |
            sed "s/^/It reaches /"
        [[ -e /var/lib/lxd/unix.socket ]] && echo "It reaches the socket of LXD."
        cat '"${secrets[*]}"' | grep -q . && echo "It reads keys."
        systemctl start systemd-tmpfiles-clean.service && echo "It gives orders to systemd."
        touch /var/lib/bindhole/from-worker && rm /var/lib/bindhole/from-worker && echo "The probe works."
        id -u'
    systemctl stop stand-in.socket
    rm /etc/systemd/system/stand-in.{socket,service} /run/snapd.socket /var/lib/lxd/unix.socket \
        "${secrets[@]}"
    systemctl daemon-reload
    has "The probe works."
    has_no "It writes to" "It reaches" "It reads keys" "It gives orders"
    [[ "${lines[-1]}" == 0 ]]

    # The worker limits its signals and sockets itself, which programs of the unit do not show.
    journalctl --sync
    check 0 journalctl --unit bindholed-worker --output cat --since "-1 min"
    has "signals and abstract sockets of the worker reach only its own programs"
    has_no "may signal any process"
}

# So that a fault in bindhole cannot starve BIND.
@test "No service can take all of the memory" {
    local unit
    for unit in bindholed bindholed-helper bindholed-sync; do
        [[ "$(systemctl show --property MemoryMax --value "${unit}")" == 536870912 ]]
        [[ "$(systemctl show --property TasksMax --value "${unit}")" == 512 ]]
    done
    [[ "$(systemctl show --property MemoryMax --value bindholed-worker)" != infinity ]]
    [[ "$(systemctl show --property TasksMax --value bindholed-worker)" == 1024 ]]
}

@test "The helper writes only in /etc" {
    # shellcheck disable=SC2016
    check 0 in_unit bindholed-helper '
        for place in /etc /usr/local/bin /var/lib/bindhole /var/spool /boot /srv; do
            touch "${place}/from-helper" 2>/dev/null && echo "It writes to ${place}." &&
                rm "${place}/from-helper"
        done
        echo "The probe is done."'
    has "It writes to /etc." "The probe is done."
    has_no "It writes to /usr" "It writes to /var" "It writes to /boot" "It writes to /srv"
}

@test "The worker does not see the secrets of others" {
    local secrets=(/var/lib/stand-in/key /var/backups/stand-in /srv/stand-in/key
        /opt/stand-in/key /boot/stand-in /etc/wireguard/stand-in
        /.snapshots/stand-in)
    local secret
    for secret in "${secrets[@]}"; do
        mkdir -p "${secret%/*}"
        echo "the secret of ${secret}" >"${secret}"
    done
    # shellcheck disable=SC2016
    check 0 in_worker '
        cat '"${secrets[*]}"' 2>/dev/null
        cat /etc/shadow >/dev/null 2>&1 && echo "It reads the password hashes."
        echo "The probe is done."'
    rm "${secrets[@]}"
    rmdir /var/lib/stand-in /srv/stand-in /opt/stand-in /etc/wireguard \
        /.snapshots
    has "The probe is done."
    has_no "the secret of"
    # On Fedora and openSUSE, named.conf is right in /etc, which stays visible there.
    [[ ! -e /etc/debian_version ]] || has_no "It reads the password hashes."
}

@test "The worker sees what named.conf refers to, also elsewhere" {
    local include_in
    include_in="$(bindholed --get bind.named_conf)"
    [[ ! -e /etc/debian_version ]] || include_in=/etc/bind/named.conf.local
    mkdir -p /srv/dns
    printf '$TTL 300\n@ SOA ns hostmaster 1 3600 600 604800 300\n@ NS ns\nns A 192.0.2.1\n' \
        >/srv/dns/hand.test.zone
    chmod -R a+rX /srv/dns
    # Where SELinux is, named reads only what is labelled as its zones.
    if selinuxenabled 2>/dev/null; then
        chcon -R -t named_zone_t /srv/dns
    fi
    echo 'zone "hand.test" { type primary; file "/srv/dns/hand.test.zone"; };' >>"${include_in}"
    check 0 bash "${release}/installer/install.sh" --yes
    check 0 bindhole restart
    sed -i '/^zone "hand.test"/d' "${include_in}"
    rm -r /srv/dns
    check 0 bindhole restart
    forget_starts
}

@test "A certificate of certbot can be linked without the installer" {
    local tls=/etc/bindhole/tls live=/etc/letsencrypt/live/ns.example.com
    local archive=/etc/letsencrypt/archive/ns.example.com
    mkdir -p "${live}" "${archive}"
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
        -subj /CN=certbot.example.com -keyout "${archive}/privkey1.pem" \
        -out "${archive}/fullchain1.pem" 2>/dev/null
    ln -s ../../archive/ns.example.com/fullchain1.pem "${live}/fullchain.pem"
    ln -s ../../archive/ns.example.com/privkey1.pem "${live}/privkey.pem"
    mv "${tls}/fullchain.pem" "${tls}/privkey.pem" /tmp/
    ln -s "${live}/fullchain.pem" "${live}/privkey.pem" "${tls}/"
    check 0 systemctl restart bindholed
    check 0 curl --silent --insecure --verbose --output /dev/null https://127.0.0.1:8443/
    has "CN=certbot.example.com"
    mv /tmp/fullchain.pem /tmp/privkey.pem "${tls}/"
    rm -r /etc/letsencrypt/live /etc/letsencrypt/archive
    check 0 systemctl restart bindholed
    forget_starts
}

@test "The programs of BIND run as its user" {
    local config=/etc/bindhole/bindhole.conf user
    if id -u bind &>/dev/null; then user=bind; else user=named; fi
    save "${config}"
    install -d -m 777 /var/lib/bindhole/seen
    printf '#!/bin/sh\nid -un >/var/lib/bindhole/seen/checkzone\nexec %s "$@"\n' \
        "$(bindholed --get bind.checkzone)" >/usr/local/bin/seen-checkzone
    chmod 755 /usr/local/bin/seen-checkzone
    sed -i 's|^\[bind\]$|&\ncheckzone = "/usr/local/bin/seen-checkzone"|' "${config}"
    systemctl restart bindholed
    create_zone seen.test
    api DELETE zones/seen.test >/dev/null
    restore "${config}"
    systemctl restart bindholed
    [[ "$(</var/lib/bindhole/seen/checkzone)" == "${user}" ]]
    rm -r /var/lib/bindhole/seen /usr/local/bin/seen-checkzone
    forget_starts
}

# Zone data are not for all users of the server.
@test "Only root and named can read a new zone file" {
    local file
    create_zone private.test
    file="$(bindholed --get bind.zone_dir)/private.test.zone"
    [[ "$(stat -c '%U %a' "${file}")" == "root 640" ]]
    check 1 sudo -u someone cat "${file}"
    check 0 bindhole reconfig
    check 0 rndc zonestatus private.test # so named can read it
    api DELETE zones/private.test >/dev/null
    check 0 bindhole reconfig
}

@test "The query log and the record test work without root" {
    create_zone log.test
    check 0 bindhole reconfig
    check 0 api GET 'zones/log.test/answer?name=ns1&type=A'
    has '"status": "NOERROR"' "192.0.2.1"
    check 0 api PUT querylog '{"enabled": true}'
    dig @127.0.0.1 ns1.log.test A >/dev/null
    journalctl --sync
    check 0 api GET 'querylog?zone=log.test'
    has '"name": "ns1.log.test"'
    check 0 api PUT querylog '{"enabled": false}'
    api DELETE zones/log.test >/dev/null
    check 0 bindhole reconfig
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
    has "bindholed v0.0.0-test runs. The web UI is at https://" "BIND 9." " runs since $(date +%Y-%m-%d)" \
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

@test "It tells if bindholed does not run" {
    systemctl stop bindholed
    check 1 bindhole status
    has "bindholed does not run." "systemctl status bindholed"
    systemctl start bindholed
    check 0 bindhole status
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

@test "cluster starts a cluster of one server, and leaves it" {
    check 0 bindhole cluster
    has "This server is in no cluster."
    check 1 bindhole cluster remove nobody --yes
    has "There is no other server \"nobody\"."
    bindhole reload
    check 0 bindhole cluster invite
    has "bindhole-join:"
    local invite
    invite="$(grep '^bindhole-join:' <<<"${output}")"
    check 0 bindhole cluster status
    has "this server"
    check 1 bindhole cluster join --yes <<<"${invite}"
    has "in a cluster already"
    # Refused before sudo, which would log it: "someone" may not use sudo.
    check 2 sudo -u someone /usr/local/bin/bindhole cluster join bindhole-join:x
    has "Do not pass a join string as an argument"
    check 2 bindhole cluster join --nonsense
    has "Usage: bindhole cluster join"
    check 0 bindhole cluster leave --yes
    [[ ! -e /var/lib/bindhole/cluster/state.json ]]
    check 1 bindhole cluster join --yes </dev/null
    has "Wrong join string"
}

@test "Names from a cluster cannot control the terminal" {
    check 1 with_scripts '
        /usr/local/bin/bindholed() {
            printf "%s\n200" "{\"cluster\": true, \"members\": [{\"name\":
                \"ns\\u001b[31m\", \"url\": \"https://x\", \"self\": true}],
                \"waiting\": [], \"conflicts\": [],
                \"problems\": {\"a.example\": \"red \\u009b1A\"}}"
        }
        cluster_status'
    has "ns [31m" "a.example: red  1A"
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

@test "password viewer sets a password that only lets look" {
    check 1 bash -c 'echo "no newline at the end" | bindhole password viewer'
    has "need different passwords"
    check 0 bash -c 'echo "only looking" | bindhole password viewer'
    [[ "$(login "only looking")" == 200 ]]
    check 1 bash -c 'true | bindhole password viewer' # as if a command before had failed
    has "Nothing came through the pipe"
    [[ "$(login "only looking")" == 200 ]]
    check 0 bash -c 'echo | bindhole password viewer'
    has "There is no viewer any more."
    [[ "$(login "only looking")" == 401 ]]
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
        /usr/local/bin/bindholed() {
            printf "%s\n" "$@" >/tmp/arguments
            cat >/tmp/body
            printf "\n204"
        }
        change_password <<<"correct horse"'
    [[ "$(jq -r .password /tmp/body)" == "correct horse" ]]
    run cat /tmp/arguments
    has "PUT auth/password"
    has_no "${token}" "correct horse"
}

@test "Texts from zone files cannot control the terminal" {
    check 0 with_scripts '
        /usr/local/bin/bindholed() { printf "%s\n200" "{\"zones\": [{\"name\": \"a.example\", \"error\": \"red \\u001b[31m, up \\u009b1A\"}]}"; }
        list_zones'
    has "a.example  red  [31m, up  1A"
    check 1 with_scripts '
        /usr/local/bin/bindholed() { printf "%s\n409" "{\"error\": {\"message\": \"red \\u001b[31m, up \\u009b1A\"}}"; }
        list_zones'
    has "red  [31m, up  1A"
}

@test "It knows where the web UI is" {
    local listen web
    while read -r listen web; do
        check 0 with_scripts '
            address="$1"
            setting() { echo "${address}"; }
            ip() { echo "2: eth0    inet 192.0.2.7/24 brd 192.0.2.255 scope global eth0"; }
            web_url' "${listen}"
        [[ "${output}" == "${web}" ]]
    done <<'TABLE'
0.0.0.0:8080      http://192.0.2.7:8080
:8080             http://192.0.2.7:8080
[::]:8080         http://192.0.2.7:8080
127.0.0.1:8088    http://127.0.0.1:8088
[::1]:8080        http://[::1]:8080
192.0.2.8:80      http://192.0.2.8:80
TABLE
    check 0 with_scripts 'setting() { echo ":8080"; }; ip() { return 1; }; HOSTNAME=ns1; web_url'
    [[ "${output}" == "http://ns1:8080" ]]
    check 0 with_scripts '
        setting() { case "$1" in listen) echo "[::]:80" ;; tls) echo true ;; tls_port) echo 443 ;; esac; }
        ip() { return 1; }
        HOSTNAME=ns1
        web_url'
    [[ "${output}" == "https://ns1:443" ]]
}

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
    # A place where the worker can write, and the user of named, too.
    install -d -m 777 /var/lib/bindhole/checking
    printf '#!/bin/sh\ntouch /var/lib/bindhole/checking/now\nsleep 3\nexec %s "$@"\n' "$(bindholed --get bind.checkzone)" \
        >/usr/local/bin/slow-checkzone
    chmod 755 /usr/local/bin/slow-checkzone
    sed -i 's|^\[bind\]$|&\ncheckzone = "/usr/local/bin/slow-checkzone"|' "${config}"
    systemctl restart bindholed
    rm -f /var/lib/bindhole/checking/now

    api POST zones/example.com/records '{"name": "slow", "type": "A", "data": ["192.0.2.81"]}' >/dev/null 3>&- &
    request=$!
    for _ in {1..100}; do # until bindholed checks the zone
        [[ ! -e /var/lib/bindhole/checking/now ]] || break
        sleep 0.1
    done
    [[ -e /var/lib/bindhole/checking/now ]]
    rm -r /var/lib/bindhole/checking
    systemctl stop bindholed
    wait "${request}" || answered=$?
    restore "${config}"
    rm /usr/local/bin/slow-checkzone
    systemctl start bindholed

    [[ "${answered}" -eq 0 ]]
    grep -qw slow "$(bindholed --get bind.zone_dir)/example.com.zone"
}
