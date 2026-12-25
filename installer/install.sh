#!/bin/bash
# Installs or upgrades bindhole, and installs BIND if it is missing. An upgrade
# keeps the configuration, password and zones. Expects the binary of
# `make build` in ../bin.
# For a release, online-install.sh downloads it and then runs this.
set -euo pipefail
umask 022

PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly here
readonly binary="${here%/*}/bin/bindholed"
readonly config="/etc/bindhole/bindhole.conf"
unattended=""  # set by --yes
web_options=() # what --tls and --system-ports ask of bindholed
no_tls=""      # set by --no-tls
bind_failed="" # set if the new BIND does not start

# shellcheck source=installer/advanced/Scripts/COL_TABLE
source "${here}/advanced/Scripts/COL_TABLE"
# shellcheck source=installer/advanced/Scripts/utils.sh
source "${here}/advanced/Scripts/utils.sh"
# shellcheck source=installer/advanced/Scripts/status.sh
source "${here}/advanced/Scripts/status.sh"
# shellcheck source=installer/advanced/Scripts/password.sh
source "${here}/advanced/Scripts/password.sh"

usage() {
    cat <<'TEXT'
Usage: bash install.sh [--yes] [--tls | --no-tls] [--system-ports]

Installs bindhole on this server, or upgrades it. Run it as root.

  --yes           do not ask any questions, not even for a password
  --tls           use TLS: the web UI is at port 8443, and port 8080 redirects
                  there. A new installation does so anyway, an upgrade only with
                  this option
  --no-tls        do not use TLS for a new installation: others on the network
                  can then read the password
  --system-ports  use port 80 in place of 8080, and with TLS 443 in place of
                  8443
TEXT
}

# detect_system [FILE]: BIND's paths and package differ between distributions.
detect_system() {
    local ID="" ID_LIKE="" VERSION_ID="" PRETTY_NAME="this system"
    # shellcheck source=/dev/null
    source "${1:-/etc/os-release}"
    case " ${ID} ${ID_LIKE} " in
        *" debian "*)
            family="Debian"
            bind_package="bind9"
            dig_package="bind9-dnsutils"
            named_conf="/etc/bind/named.conf"
            # The place for what admins add.
            include_in="/etc/bind/named.conf.local"
            zone_conf="/etc/bind/named.conf.bindhole"
            zone_dir="/etc/bind/zones"
            ;;
        *" fedora "*)
            family="Fedora"
            bind_package="bind"
            dig_package="bind-utils"
            named_conf="/etc/named.conf"
            include_in="${named_conf}"
            zone_conf="/etc/named.conf.bindhole"
            zone_dir="/var/named/bindhole"
            ;;
        *" suse "*)
            family="openSUSE"
            bind_package="bind"
            dig_package="bind-utils"
            named_conf="/etc/named.conf"
            include_in="${named_conf}"
            zone_conf="/etc/named.conf.bindhole"
            zone_dir="/var/lib/named/bindhole"
            ;;
        *) die "bindhole does not work on ${PRETTY_NAME}, only on Debian, Ubuntu, Fedora and openSUSE." ;;
    esac
    system="${PRETTY_NAME}"

    local major="${VERSION_ID%%.*}" oldest="" # the oldest tested release
    case "${ID}" in
        debian) oldest=13 major="${major:-13}" ;; # testing has no version
        ubuntu) oldest=26 ;;
        opensuse-leap) oldest=16 ;;
        fedora | opensuse-tumbleweed) oldest=0 major=0 ;;
    esac
    if [[ -z "${oldest}" || "${major}" -lt "${oldest}" ]]; then
        info "bindhole is not tested on ${system}. It goes on as on ${family}."
    fi
}

# Debian's curl only recommends them, and `bindhole update` needs them.
lacks_ca_certificates() {
    [[ "${family}" == Debian && ! -s /etc/ssl/certs/ca-certificates.crt ]]
}

# new_bind: BIND is new here, so start_services has to start it.
find_missing() {
    missing=()
    new_bind=""
    if ! command -v named >/dev/null; then
        missing+=("${bind_package}")
        new_bind=yes
    fi
    command -v dig >/dev/null || missing+=("${dig_package}")
    command -v curl >/dev/null || missing+=(curl)
    command -v jq >/dev/null || missing+=(jq)
    if lacks_ca_certificates; then
        missing+=(ca-certificates)
    fi
}

install_packages() {
    local command
    if [[ "${#missing[@]}" -eq 0 ]]; then
        return
    fi
    info "Installing ${missing[*]} ..."
    case "${family}" in
        Debian)
            export DEBIAN_FRONTEND=noninteractive
            # One source that does not answer is no reason to stop here.
            quietly apt-get update || true
            # A new system may just be installing its updates.
            quietly apt-get install -y --no-install-recommends \
                -o DPkg::Lock::Timeout=300 "${missing[@]}" || true
            ;;
        Fedora) quietly dnf install -y "${missing[@]}" || true ;;
        openSUSE)
            quietly zypper --non-interactive install --no-recommends \
                "${missing[@]}" || true
            ;;
    esac
    # The exit codes say little: some of zypper's only hint at a restart.
    for command in named dig curl jq; do
        command -v "${command}" >/dev/null ||
            die "${command} is still missing. Install it, and then start this again."
    done
    ! lacks_ca_certificates ||
        die "ca-certificates is still missing. Install it, and then start this again."
    ok "Installed ${missing[*]}"
}

create_users() {
    # Its members may run bindhole status and zones list without sudo.
    getent group bindhole >/dev/null || groupadd --system bindhole
    create_service_user "${WEB_USER}"
    create_service_user "${SYNC_USER}"
}

# create_service_user NAME: a user without rights, home or login, and its group.
create_service_user() {
    getent group "$1" >/dev/null || groupadd --system "$1"
    getent passwd "$1" >/dev/null ||
        useradd --system --gid "$1" --no-create-home \
            --home-dir /nonexistent --shell /usr/sbin/nologin "$1"
}

install_files() {
    local completions=/usr/local/share/bash-completion/completions
    mkdir -p /usr/local/bin /usr/local/share/man/man8 "${completions}"
    install -m 755 "${binary}" "${BINDHOLED}"
    install -m 755 "${here}/bindhole" /usr/local/bin/bindhole
    rm -rf /usr/lib/bindhole
    mkdir /usr/lib/bindhole
    install -m 644 "${here}"/advanced/Scripts/* /usr/lib/bindhole/
    install -m 755 "${here}/uninstall.sh" /usr/lib/bindhole/uninstall.sh
    install -m 755 "${here}/online-install.sh" \
        /usr/lib/bindhole/online-install.sh
    install -m 644 "${here}/manpages/bindhole.8" \
        /usr/local/share/man/man8/bindhole.8
    install -m 644 "${here}/advanced/bash-completion/bindhole.bash" \
        "${completions}/bindhole"
    create_users
    ok "Installed bindhole ${version}"
}

# is_trusted_dir DIR: whether root runs or trusts what is there, so that the
# worker must not write in it. Of /etc, only the directories of BIND are for the
# worker.
is_trusted_dir() {
    local dir
    dir="$(realpath -m -- "$1")/"
    case "${dir}" in
        /etc/bind/* | /etc/named/* | /etc/named.d/*) return 1 ;;
        // | /var/ | /var/lib/ | /var/cache/ | /var/log/ | /opt/) return 0 ;;
        /etc/* | /boot/* | /root/* | /run/*) return 0 ;;
        /usr/* | /bin/* | /sbin/*) return 0 ;;
        /lib/* | /lib64/* | /var/spool/*) return 0 ;;
        /var/lib/dpkg/* | /var/lib/rpm/* | /var/lib/systemd/*) return 0 ;;
    esac
    return 1
}

# write_paths: the directories that the worker has to write in: those of the
# config file, and where named.conf keeps parts on this distribution. Those
# files that are right in /etc, the helper writes.
write_paths() {
    local key dir
    for key in state_dir bind.zone_dir bind.named_conf bind.zone_conf; do
        dir="$(setting "${key}")" || return
        if [[ "${key}" == *_conf ]]; then
            dir="${dir%/*}"
            [[ "$(realpath -m -- "${dir:-/}")" != /etc ]] || continue
        fi
        if is_trusted_dir "${dir:-/}"; then
            fail "${key} would let bindholed-worker write to ${dir:-/}, which root trusts."
            return 1
        fi
        printf 'ReadWritePaths="-%s"\n' "${dir//%/%%}"
    done
    case "${family:-}" in
        Fedora) printf 'ReadWritePaths=-/etc/named\n' ;;
        openSUSE) printf 'ReadWritePaths=-/etc/named.d\n' ;;
    esac
}

# token_path: the helper writes in /etc, and makes a missing API token, which
# can be elsewhere.
token_path() {
    local file dir
    file="$(setting auth.token_file)" || return
    dir="${file%/*}"
    case "$(realpath -m -- "${dir:-/}")/" in
        /etc/*) ;;
        *) printf 'ReadWritePaths="-%s"\n' "${dir//%/%%}" ;;
    esac
}

# key_paths: hides the directories for the TLS keys of other services, unless
# the certificate or key of the web UI links into one.
key_paths() {
    local dir file
    for dir in /etc/ssl/private /etc/pki/tls/private; do
        for file in "${config%/*}"/tls/{fullchain,privkey}.pem; do
            [[ "$(readlink -f "${file}")" != "${dir}"/* ]] || continue 2
        done
        printf 'InaccessiblePaths=-%s\n' "${dir}"
    done
}

# worker_view: what the worker sees of the system, as named.conf and the config
# file need it.
worker_view() {
    "${BINDHOLED}" --view "${family}" ||
        info "So bindholed-worker sees the whole system." \
            "Correct ${config} or named.conf, and start this again." >&2
}

install_units() {
    local paths token view text
    # systemd leaves out what does not exist at the start.
    mkdir -p "$(setting state_dir)"
    paths="$(write_paths)" ||
        die "Correct ${config}, and then start this again."
    view="$(worker_view)"
    token="$(token_path)" || die "Correct ${config}, and then start this again."
    text="$(<"${here}/advanced/Templates/bindholed-worker.service")"
    text="${text/@WRITE_PATHS@/"${paths}"}"
    text="${text/@VIEW@/"${view}"}"
    printf '%s\n' "${text/@KEY_PATHS@/"$(key_paths)"}" \
        >/etc/systemd/system/bindholed-worker.service
    text="$(<"${here}/advanced/Templates/bindholed-helper.service")"
    printf '%s\n' "${text/@TOKEN_PATH@/"${token}"}" \
        >/etc/systemd/system/bindholed-helper.service
    install -m 644 "${here}/advanced/Templates/bindholed.service" \
        "${here}/advanced/Templates/bindholed-sync.service" /etc/systemd/system/
    chmod 644 /etc/systemd/system/bindholed-{worker,helper}.service
    systemctl daemon-reload
}

install_config() {
    local text
    if [[ -e "${config}" ]]; then
        setting listen >/dev/null ||
            die "Correct ${config}, and then start this again."
        ok "Kept ${config}"
        return
    fi
    text="$(<"${here}/advanced/Templates/bindhole.conf")"
    text="${text//@NAMED_CONF@/${named_conf}}"
    text="${text//@ZONE_CONF@/${zone_conf}}"
    text="${text//@ZONE_DIR@/${zone_dir}}"
    mkdir -p /etc/bindhole
    install -m 600 /dev/null "${config}" # it will have the hash of the password
    printf '%s\n' "${text}" >"${config}"
    if [[ -z "${no_tls}" && " ${web_options[*]} " != *" --enable-tls "* ]]; then
        web_options+=(--enable-tls)
    fi
    ok "Created ${config}"
}

# The options for the web UI go into the config file, on an upgrade too.
set_web_options() {
    local output
    if [[ "${#web_options[@]}" -eq 0 ]]; then
        return
    fi
    output="$("${BINDHOLED}" "${web_options[@]}" 2>&1)" ||
        die "${output#bindholed: }. Correct this, and then start this again."
    ok "${output}"
}

# bindholed would make it with the first zone. But on Fedora and openSUSE named
# may create files there, and could make a directory of its own first.
create_zone_dir() {
    local dir
    dir="$(setting bind.zone_dir)"
    [[ -e "${dir}" || -L "${dir}" ]] || (umask 022 && mkdir -p "${dir}")
}

# bindholed adds the include line, as it checks the result and keeps a backup.
include_zones() {
    local file output=""
    # The second one is for a named.conf that does not include the first one.
    for file in "${include_in}" "$(setting bind.named_conf)"; do
        if output="$("${BINDHOLED}" --add-include "${file}" 2>&1)"; then
            ok "${output}"
            return
        fi
    done
    die "${output#bindholed: } named.conf is unchanged. Correct this, and then start this again."
}

start_services() {
    local since
    if [[ -n "${new_bind}" ]]; then
        # Debian has already done it.
        if ! quietly systemctl enable --now named; then
            bind_failed=yes # the web UI helps to correct named.conf, so go on
        fi
    fi
    quietly systemctl enable bindholed
    since="$(date '+%Y-%m-%d %H:%M:%S')"
    if ! quietly systemctl restart bindholed; then
        journalctl --sync || true
        journalctl --identifier bindholed --since "${since}" \
            --no-pager --output cat >&2 || true
        die "bindholed does not start. Correct this, and then start this again."
    fi
    ok "Started bindholed"
}

ask_password() {
    local code=1
    if [[ -n "$(setting auth.password_hash)" ]]; then
        return
    fi
    if [[ -z "${unattended}" ]]; then
        info "The web UI needs a password with at least 8 characters. To skip this, press ENTER."
        while [[ "${code}" -eq 1 ]]; do
            code=0
            change_password || code=$?
        done
    fi
    if [[ "${code}" -ne 0 ]]; then
        info "Nobody can log in to the web UI yet. To set a password: bindhole password"
    fi
}

show_firewall() {
    local listen
    listen="$(setting listen)"
    info "The firewall may keep other machines out. To let them use DNS and the web UI:"
    echo "      firewall-cmd --permanent --add-service=dns"
    echo "      firewall-cmd --permanent --add-port=${listen##*:}/tcp"
    if [[ "$(setting tls)" == true ]]; then
        echo "      firewall-cmd --permanent --add-port=$(setting tls_port)/tcp"
    fi
    echo "      firewall-cmd --reload"
}

show_result() {
    local listen
    echo
    api GET info >/dev/null || exit 1
    show_status || true # BIND may be off for a reason
    if systemctl is-active --quiet firewalld; then
        show_firewall
    fi
    if [[ "$(setting bind.insecure_defaults)" == false ]]; then
        info "Only servers that named.conf allows can copy zones. Add secondaries under Settings."
    fi
    if [[ "$(setting tls)" == true ]]; then
        info "The certificate is in ${config%/*}/tls. Browsers warn while it is self-signed."
    else
        listen="$(setting listen)"
        case "${listen%:*}" in
            127.* | "[::1]" | localhost) ;;
            *) info "The web UI uses plain HTTP: others on the network may read the password." ;;
        esac
    fi
    info "For more, see: man bindhole"
}

describe_web_options() {
    local option
    for option in "${web_options[@]}"; do
        echo
        case "${option}" in
            --enable-tls)
                echo "  It turns on TLS for the web UI, with a self-signed certificate if there is none."
                ;;
            --system-ports) echo "  It moves the web UI to port 80, or with TLS to port 443." ;;
        esac
    done
}

describe() {
    local old
    echo
    if [[ -x "${BINDHOLED}" ]] &&
        old="$("${BINDHOLED}" --version 2>/dev/null)"; then
        echo "  This replaces bindhole ${old} with ${version}. The configuration, the password"
        echo "  and the zones stay."
        getent passwd "${WEB_USER}" >/dev/null ||
            echo "  From now on the web UI runs as the new user ${WEB_USER}, not as root."
    else
        echo "  This installs bindhole ${version} on ${system}:"
        echo
        echo "    - the service bindholed, which has the web UI, as the user ${WEB_USER}"
        echo "    - the service bindholed-worker, which checks logins and changes BIND"
        echo "    - the service bindholed-helper, which does for it what only root can do"
        echo "    - the service bindholed-sync, which sends the messages of a cluster"
        echo "    - the command bindhole"
        echo "    - a line in ${include_in} that includes your zones"
        if [[ -z "${no_tls}" ]]; then
            echo
            echo "  The web UI uses TLS, with a self-signed certificate until you replace it."
        fi
    fi
    describe_web_options
    echo
    echo "  It stops zone transfers, and BIND telling its version and host name, where"
    echo "  named.conf does not set them. Secondary name servers then cannot copy your"
    echo "  zones until you allow them. Where BIND would look up names of other zones"
    echo "  for everyone, it then only does so for the networks of this server. To keep"
    echo "  BIND's defaults instead, set insecure_defaults = true in the [bind] table of"
    echo "  ${config}."
    if [[ "${#missing[@]}" -gt 0 ]]; then
        echo
        echo "  It also installs these packages of the system: ${missing[*]}"
    fi
    echo
}

parse_arguments() {
    local argument
    for argument in "$@"; do
        case "${argument}" in
            --yes) unattended=yes ;;
            --tls) web_options+=(--enable-tls) ;;
            --no-tls) no_tls=yes ;;
            --system-ports) web_options+=(--system-ports) ;;
            -h | --help)
                usage
                exit
                ;;
            *)
                usage >&2
                exit 2
                ;;
        esac
    done
}

main() {
    parse_arguments "$@"
    [[ -z "${no_tls}" || " ${web_options[*]} " != *" --enable-tls "* ]] ||
        die "Use either --tls or --no-tls."
    [[ "${EUID}" -eq 0 ]] || die "Run this as root, for example with sudo."
    [[ -d /run/systemd/system ]] ||
        die "bindhole needs a system that runs with systemd."
    [[ -f "${binary}" ]] ||
        die "There is no ${binary}. Build it first, with: make build"
    version="$("${binary}" --version)" ||
        die "${binary} does not run on this machine."
    detect_system
    find_missing

    if [[ -z "${unattended}" ]]; then
        [[ -t 0 ]] ||
            die "There is no terminal for questions. To go without them, use --yes."
        describe
        confirm "Go on?" || die "Nothing has changed."
    fi
    install_packages
    install_files
    install_config
    set_web_options
    # Before anything is made in a directory that it must not be in.
    write_paths >/dev/null ||
        die "Correct ${config}, and then start this again."
    create_zone_dir
    install_units
    include_zones
    start_services
    ask_password
    show_result
    check_bind
}

# check_bind lets scripts notice that there is no DNS server.
check_bind() {
    [[ -z "${bind_failed}" ]] ||
        die "BIND does not start. To see why: systemctl status named"
}

# The tests source this file to call single functions.
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    main "$@"
fi
