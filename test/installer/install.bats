#!/usr/bin/env bats
# Tests install.sh. Each test goes on with the server as the one before has left it.

# shellcheck source=test/installer/helpers.bash
source "${BATS_TEST_DIRNAME}/helpers.bash"

setup_file() { copy_release; }

install() { bash "${release}/installer/install.sh" "$@"; }

# detect LINE...: what install.sh detects with these lines as /etc/os-release.
detect() {
    printf '%s\n' "$@" >/tmp/os-release
    bash -c 'source "$1"
        detect_system /tmp/os-release
        echo "${family} ${bind_package} ${dig_package} ${include_in}:${named_conf} ${zone_conf} ${zone_dir}"' \
        - "${release}/installer/install.sh"
}

@test "It knows how the systems package BIND" {
    local debian="Debian bind9 bind9-dnsutils /etc/bind/named.conf.local:/etc/bind/named.conf /etc/bind/named.conf.bindhole /etc/bind/zones"
    local fedora="Fedora bind bind-utils /etc/named.conf:/etc/named.conf /etc/named.conf.bindhole /var/named/bindhole"
    local suse="openSUSE bind bind-utils /etc/named.conf:/etc/named.conf /etc/named.conf.bindhole /var/lib/named/bindhole"

    [[ "$(detect ID=debian 'VERSION_ID="13"')" == "${debian}" ]]
    [[ "$(detect ID=debian)" == "${debian}" ]] # testing has no version
    [[ "$(detect ID=ubuntu ID_LIKE=debian 'VERSION_ID="26.04"')" == "${debian}" ]]
    [[ "$(detect ID=fedora VERSION_ID=45)" == "${fedora}" ]]
    [[ "$(detect 'ID="opensuse-leap"' 'ID_LIKE="suse opensuse"' 'VERSION_ID="16.0"')" == "${suse}" ]]
    [[ "$(detect 'ID="opensuse-tumbleweed"' 'ID_LIKE="opensuse suse"' 'VERSION_ID="20261214"')" == "${suse}" ]]
}

@test "It warns about a system that bindhole is not tested on" {
    check 0 detect ID=debian 'VERSION_ID="12"' 'PRETTY_NAME="Debian GNU/Linux 12 (bookworm)"'
    has "bindhole is not tested on Debian GNU/Linux 12 (bookworm). It goes on as on Debian."
    check 0 detect ID=ubuntu ID_LIKE=debian 'VERSION_ID="24.04"' 'PRETTY_NAME="Ubuntu 24.04 LTS"'
    has "bindhole is not tested on Ubuntu 24.04 LTS." "Debian bind9 "
    check 0 detect 'ID="opensuse-leap"' 'ID_LIKE="suse opensuse"' 'VERSION_ID="15.6"' 'PRETTY_NAME="openSUSE Leap 15.6"'
    has "bindhole is not tested on openSUSE Leap 15.6." "openSUSE bind "
    check 0 detect ID=linuxmint 'ID_LIKE="ubuntu debian"' 'VERSION_ID="22"' 'PRETTY_NAME="Linux Mint 22"'
    has "bindhole is not tested on Linux Mint 22." "Debian bind9 "
    check 0 detect 'ID="rocky"' 'ID_LIKE="rhel centos fedora"' 'VERSION_ID="9.5"' 'PRETTY_NAME="Rocky Linux 9.5"'
    has "bindhole is not tested on Rocky Linux 9.5. It goes on as on Fedora." "Fedora bind "

    check 1 detect ID=arch 'PRETTY_NAME="Arch Linux"'
    has "bindhole does not work on Arch Linux, only on Debian, Ubuntu, Fedora and openSUSE."
}

@test "It shows why a package cannot be installed" {
    check 1 bash -c 'source "$1"
        family=Debian missing=(bind9 jq)
        apt-get() { echo "E: Unable to locate package"; return 100; }
        command() { [[ "$2" != jq ]]; }
        install_packages' - "${release}/installer/install.sh"
    has "Installing bind9 jq" "E: Unable to locate package" "jq is still missing"
}

@test "It shows how to open the firewall" {
    check 0 bash -c 'source "$1"
        api() { :; }
        show_status() { :; }
        setting() { echo "0.0.0.0:8088"; }
        systemctl() { [[ "$*" == "is-active --quiet firewalld" ]]; }
        show_result' - "${release}/installer/install.sh"
    has "firewall-cmd --permanent --add-service=dns" "firewall-cmd --permanent --add-port=8088/tcp" "firewall-cmd --reload"
    has_no "add-port=443"

    check 0 bash -c 'source "$1"
        setting() { case "$1" in listen) echo "0.0.0.0:80" ;; tls) echo true ;; tls_port) echo 443 ;; esac; }
        show_firewall' - "${release}/installer/install.sh"
    has "add-port=80/tcp" "add-port=443/tcp"
}

@test "It warns about plain HTTP, unless only this machine can reach the web UI" {
    # shellcheck disable=SC2016
    local result='source "$1"
        api() { :; }
        show_status() { :; }
        setting() { if [[ "$1" == tls ]]; then echo "${TLS:-false}"; else echo "${LISTEN}"; fi; }
        systemctl() { return 1; }
        show_result'
    LISTEN="0.0.0.0:8080" check 0 bash -c "${result}" - "${release}/installer/install.sh"
    has "plain HTTP"
    LISTEN="127.0.0.1:8080" check 0 bash -c "${result}" - "${release}/installer/install.sh"
    has_no "plain HTTP"
    LISTEN="0.0.0.0:8080" TLS=true check 0 bash -c "${result}" - "${release}/installer/install.sh"
    has "Browsers warn while it is self-signed."
    has_no "plain HTTP"
}

@test "It goes on, but fails at the end, if the new BIND does not start" {
    check 1 bash -c 'source "$1"
        new_bind=yes
        systemctl() { [[ "$*" != "enable --now named" ]]; }
        start_services
        echo "It goes on."
        check_bind' - "${release}/installer/install.sh"
    has "Started bindholed" "It goes on." "BIND does not start"
}

@test "It does nothing if it cannot work" {
    check 2 install --nonsense
    has "Usage:"
    check 0 install --help
    has "Usage:"
    check 1 sudo -u someone bash "${release}/installer/install.sh" --yes
    has "Run this as root"
    check 1 install </dev/null
    has "use --yes"

    mv "${release}/bin/bindholed" "${release}/bin/away"
    check 1 install --yes
    has "Build it first, with: make build"
    echo "for another machine" >"${release}/bin/bindholed"
    chmod 755 "${release}/bin/bindholed"
    check 1 install --yes
    has "does not run on this machine"
    mv "${release}/bin/away" "${release}/bin/bindholed"

    [[ ! -e /usr/local/bin/bindholed && ! -e /etc/bindhole ]]
}

@test "It refuses two options that contradict each other" {
    check 1 install --yes --tls --no-tls
    has "Use either --tls or --no-tls."
    [[ ! -e /usr/local/bin/bindholed ]]
}

@test "It does nothing after a no" {
    check 1 on_terminal "bash ${release}/installer/install.sh" "Go on?" "n"
    has "This installs bindhole" "these packages of the system: bind" "Nothing has changed."
    [[ ! -e /usr/local/bin/bindholed && ! -e /etc/bindhole ]]
    [[ -z "$(command -v named)" ]]
}

@test "It installs BIND and bindhole, and asks for a password" {
    check 0 on_terminal "bash ${release}/installer/install.sh" "Go on?" "y" \
        "New password" "short" "The same again" "short" \
        "New password" "correct horse" "The same again" "battery staple" \
        "New password" "correct horse" "The same again" "correct horse"
    has "Installed bind" "at least 8 characters" "are not the same" "The password is set" "0 zones with 0 records"
    has_no "correct horse" "battery staple" "Nobody can log in"

    local service key settings=""
    for service in named bindholed; do
        check 0 systemctl is-active "${service}"
        check 0 systemctl is-enabled "${service}"
    done
    check 0 systemctl is-active bindholed-worker bindholed-helper bindholed-sync
    [[ "$(getent passwd bindhole-web)" == *:/usr/sbin/nologin ]]
    [[ "$(getent passwd bindhole-sync)" == *:/usr/sbin/nologin ]]
    for key in named_conf zone_conf zone_dir; do
        settings+=" $(bindholed --get "bind.${key}")"
    done
    check 0 detect "$(</etc/os-release)"
    [[ "${output}" == *":${settings# }" ]]
    # Made at once, so that named cannot make it first. Debian's is setgid.
    local dir
    dir="$(bindholed --get bind.zone_dir)"
    [[ "$(stat -c '%U %a' "${dir}")" =~ ^root\ 2?755$ ]]
    # A new installation never sends the password in the clear.
    [[ "$(bindholed --get listen)" == "0.0.0.0:8080" && "$(bindholed --get tls)" == true ]]
    [[ "$(stat -c '%a %U' /etc/bindhole/tls/privkey.pem)" == "600 root" ]]
    [[ "$(login "correct horse")" == 200 ]]
    check 0 command -v dig # asks BIND for the record test
    check 0 bindhole version
}

@test "curl can check certificates, as bindhole update needs" {
    [[ -e /etc/debian_version ]] || skip "only Debian's curl comes without them"
    [[ -s /etc/ssl/certs/ca-certificates.crt ]]
}

@test "BIND uses the zones of bindhole" {
    create_zone example.com
    check 0 bindhole reconfig
    check 0 rndc zonestatus example.com
    has "type: primary"
}

@test "BIND keeps its zones and its version to itself, unless told not to" {
    local config=/etc/bindhole/bindhole.conf
    check 0 dig @127.0.0.1 example.com AXFR
    has "Transfer failed"
    check 0 dig @127.0.0.1 +short version.bind TXT CH
    [[ -z "${output}" ]]

    save "${config}"
    sed -i 's/^insecure_defaults = .*/insecure_defaults = true/' "${config}"
    check 0 systemctl restart bindholed
    check 0 dig @127.0.0.1 +short version.bind TXT CH
    [[ -n "${output}" ]]

    restore "${config}"
    check 0 systemctl restart bindholed
    check 0 dig @127.0.0.1 +short version.bind TXT CH
    [[ -z "${output}" ]]
    forget_starts
}

@test "BIND looks up names of other zones only for the networks of this server" {
    local options file
    make_stranger
    local -a stranger=(in_stranger dig -b 198.51.100.7 @10.99.0.1)
    file="$(api GET config/named | jq -r .file)"
    save "${file}"

    # What the README says for other machines, with recursion as Fedora has it.
    options='{"listen-on": {"port": null, "addresses": ["any"]}, "allow-query": ["any"], "recursion": true}'
    check 0 api PUT config/named "{\"options\": ${options}}"
    [[ "$(jq -c '.options["allow-recursion"]' <<<"${output}")" == '["localnets","localhost"]' ]]
    [[ "$(jq -c .warnings <<<"${output}")" == "[]" ]]
    check 0 bindhole reconfig
    rndc scan # for the new network
    [[ "$(flags "${stranger[@]}")" == "qr aa rd" ]]
    [[ "$(flags dig @127.0.0.1)" == "qr aa rd ra" ]]

    # An older bindhole left it open, and a start of this one closes it.
    sed -i '/allow-recursion/d' "${file}"
    rndc reconfig
    [[ "$(flags "${stranger[@]}")" == "qr aa rd ra" ]]
    check 0 api GET config/named
    has "BIND looks up names of other zones for everyone."
    check 0 systemctl restart bindholed
    [[ "$(flags "${stranger[@]}")" == "qr aa rd" ]]

    restore "${file}"
    check 0 bindhole reconfig
    ip link delete to-stranger
    ip netns delete stranger
    forget_starts
}

@test "An upgrade keeps the configuration, the password and the zones" {
    local before pid old
    sed -i 's/^listen = .*/listen = "127.0.0.1:8088"/' /etc/bindhole/bindhole.conf
    before="$(everything)"
    echo >>"${release}/bin/bindholed" # so that cmp tells the new one apart
    old="$(systemctl show --property MainPID --value bindholed)"

    check 0 on_terminal "bash ${release}/installer/install.sh" "Go on?" "yes"
    has "This replaces bindhole" "Kept /etc/bindhole/bindhole.conf" "already includes" \
        "The web UI is at https://127.0.0.1:8443" "1 zone with 2 records"
    has_no "password with at least" "Nobody can log in" "packages"

    [[ "$(everything)" == "${before}" ]]
    cmp "${release}/bin/bindholed" /usr/local/bin/bindholed
    # All of them started again. Root in a container can only read the program of the helper,
    # as the others run as another user or have run something as one.
    [[ "$(systemctl show --property MainPID --value bindholed)" != "${old}" ]]
    pid="$(systemctl show --property MainPID --value bindholed-helper)"
    cmp "${release}/bin/bindholed" "/proc/${pid}/exe"
}

@test "It shows why bindholed does not start" {
    local config=/etc/bindhole/bindhole.conf
    save "${config}"
    sed -i 's/^listen = .*/listen = "127.0.0.1:53"/' "${config}" # BIND has that port
    check 1 install --yes
    has "listen tcp4 127.0.0.1:53: bind: address already in use" "bindholed does not start"
    has_no "systemd"

    echo "nonsense = 1" >>"${config}"
    check 1 install --yes
    has "nonsense" "Correct ${config}"

    restore "${config}"
    check 0 install --yes
}

@test "The worker may not write where root runs or trusts files" {
    local config=/etc/bindhole/bindhole.conf
    check 0 bash -c 'source "$1"
        for dir in / /etc /etc/bindhole /etc/systemd/system /usr/local/bin /bin /var /var/lib \
            /var/spool/cron /var/lib/dpkg/info /root; do
            is_trusted_dir "${dir}" || echo "${dir} is writable"
        done
        for dir in /etc/bind /etc/bind/zones /etc/named.d /var/named/bindhole \
            /var/lib/named/bindhole /var/lib/bindhole /srv/zones; do
            ! is_trusted_dir "${dir}" || echo "${dir} is refused"
        done' - "${release}/installer/install.sh"
    [[ -z "${output}" ]]

    save "${config}"
    sed -i 's|^zone_dir = .*|zone_dir = "/etc"|' "${config}"
    check 1 install --yes
    has "bind.zone_dir would let bindholed-worker write to /etc"
    restore "${config}"
    check 0 install --yes
}

@test "Only where the system keeps parts of named.conf may the worker write in /etc" {
    local want
    want="$(
        # shellcheck source=/dev/null
        . /etc/os-release
        case "${ID}" in
            fedora) echo "ReadWritePaths=-/etc/named" ;;
            opensuse*) echo "ReadWritePaths=-/etc/named.d" ;;
        esac
    )"
    [[ "$(grep '^ReadWritePaths=-/etc' /etc/systemd/system/bindholed-worker.service)" == "${want}" ]]
}

@test "The helper makes an API token that is not in /etc" {
    local config=/etc/bindhole/bindhole.conf
    mkdir -m 700 /var/lib/token-elsewhere
    save "${config}"
    sed -i 's|^\[auth\]$|&\ntoken_file = "/var/lib/token-elsewhere/token"|' "${config}"
    forget_starts
    check 0 install --yes
    [[ -s /var/lib/token-elsewhere/token ]]
    restore "${config}"
    forget_starts
    check 0 install --yes
    rm -r /var/lib/token-elsewhere
    forget_starts
}

@test "It does not touch a named.conf with mistakes" {
    local config=/etc/bindhole/bindhole.conf named_conf
    named_conf="$(bindholed --get bind.named_conf)"
    save "${config}"
    save "${named_conf}"
    sed -i 's/named.conf.bindhole/named.conf.other/' "${config}" # so there is no line for it yet
    echo "nonsense;" >>"${named_conf}"
    cp "${named_conf}" /tmp/with-mistake
    check 1 install --yes
    has "nonsense" "named.conf is unchanged"
    cmp "${named_conf}" /tmp/with-mistake

    rm "$(bindholed --get bind.zone_conf)" # the failed run has created it, without any zones
    restore "${named_conf}"
    restore "${config}"
    check 0 install --yes
}

@test "--tls and --system-ports change an installation, unless a port is taken" {
    local config=/etc/bindhole/bindhole.conf tls=/etc/bindhole/tls address before
    forget_starts
    sed -i 's/^listen = .*/listen = "0.0.0.0:8080"/; s/^tls = .*/tls = false/' "${config}"
    sed -i 's/^tls_port = .*/tls_port = 53/' "${config}"
    rm -r "${tls}"
    check 1 install --yes --tls # BIND has port 53
    has "${config} is unchanged" "address already in use"
    grep -qx 'tls = false' "${config}"
    sed -i 's/^tls_port = .*/tls_port = 8443/' "${config}"

    # The worker says why it cannot start, and then the web UI does not either.
    sed -i 's/^tls = .*/tls = true/' "${config}"
    mkdir "${tls}"
    echo "no certificate" >"${tls}/fullchain.pem"
    check 1 install --yes
    has "privkey.pem is missing" "bindholed does not start"
    [[ "$(systemctl is-active bindholed)" != active ]]
    rm -r "${tls}"
    sed -i 's/^tls = .*/tls = false/' "${config}"
    forget_starts

    check 0 install --yes --tls --system-ports
    has 'Set listen = "0.0.0.0:80", tls = true and tls_port = 443' "Browsers warn while it is self-signed."
    has_no "plain HTTP"
    [[ "$(stat -c '%a %U' "${tls}/privkey.pem")" == "600 root" ]]

    # Plain HTTP only redirects, and the certificate is for the addresses of the server.
    read -r _ _ _ address _ < <(ip -4 -oneline address show scope global)
    address="${address%/*}"
    check 0 curl --silent --output /dev/null --write-out '%{http_code} %{redirect_url}' \
        "http://${address}/zones?a=1"
    [[ "${output}" == "307 https://${address}/zones?a=1" ]]
    check 0 curl --silent "http://${address}/api/info"
    has "needs_tls"
    # A copy, as AppArmor may let curl read certificates only in some places, like /tmp.
    cp "${tls}/fullchain.pem" /tmp/trusted.pem
    check 0 curl --silent --show-error --cacert /tmp/trusted.pem --dump-header - \
        --header 'Content-Type: application/json' --data-binary @- "https://${address}/api/auth" \
        <<<'{"password": "correct horse"}'
    has "bindhole_session=" "HttpOnly; Secure" '"valid":true'
    check 0 bindhole status
    has "The web UI is at https://${address}:443" "1 zone with 2 records"

    # An ACME client replaces the certificate, without a restart.
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
        -subj /CN=acme.example -addext "subjectAltName=DNS:acme.example" \
        -keyout "${tls}/privkey.pem" -out "${tls}/fullchain.pem" 2>/dev/null
    cp "${tls}/fullchain.pem" /tmp/trusted.pem
    for _ in {1..30}; do # the web process looks every 10 seconds
        curl --silent --cacert /tmp/trusted.pem --resolve acme.example:443:127.0.0.1 \
            https://acme.example/api/auth/session && break
        sleep 1
    done
    check 0 curl --silent --show-error --cacert /tmp/trusted.pem \
        --resolve acme.example:443:127.0.0.1 https://acme.example/api/auth/session

    # The key may link into a private directory, which the worker may then read.
    mkdir -p /etc/ssl/private
    mv "${tls}/privkey.pem" /etc/ssl/private/bindhole-test.pem
    ln -s /etc/ssl/private/bindhole-test.pem "${tls}/privkey.pem"
    before="$(cat "${tls}"/*)"
    forget_starts
    check 0 install --yes
    [[ "$(cat "${tls}"/*)" == "${before}" ]]
    check 0 curl --silent --show-error --cacert /tmp/trusted.pem \
        --resolve acme.example:443:127.0.0.1 https://acme.example/api/auth/session
    check 0 bash /usr/lib/bindhole/uninstall.sh --purge --yes
    [[ ! -e /etc/bindhole ]]
    rm /etc/ssl/private/bindhole-test.pem
}
