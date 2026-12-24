#!/bin/bash
# Removes bindhole. BIND stays and keeps all zones, unless --purge deletes bindhole's.
# The installer puts this file into /usr/lib/bindhole.
set -euo pipefail

PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
scripts="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [[ -d "${scripts}/advanced/Scripts" ]]; then # in the source tree
    scripts="${scripts}/advanced/Scripts"
fi
# shellcheck source=installer/advanced/Scripts/COL_TABLE
source "${scripts}/COL_TABLE"
# shellcheck source=installer/advanced/Scripts/utils.sh
source "${scripts}/utils.sh"

usage() {
    cat <<'TEXT'
Usage: bash uninstall.sh [--purge] [--yes]

Removes bindhole from this server. Run it as root. BIND stays, and goes on with all
zones. The backups and the configuration of bindhole stay, too.

  --purge    also delete the zones of bindhole, the backups and the configuration.
             A server of a cluster leaves it first, so the others keep the zones.
  --yes      do not ask any questions
TEXT
}

# find_files fails if bindholed cannot read its config file.
find_files() {
    zone_conf="$(setting bind.zone_conf)" &&
        zone_dir="$(setting bind.zone_dir)" &&
        state_dir="$(setting state_dir)" &&
        token_file="$(setting auth.token_file)"
}

# find_zones stops before any deletion if bindhole cannot delete every zone, so that
# nobody ends up with half of them.
find_zones() {
    local answer errors
    answer="$(api GET zones)" || die "Only bindholed can delete its zones, so it has to run."
    errors="$(jq -r '.zones[].error // empty' <<<"${answer}")"
    if [[ -n "${errors}" ]]; then
        printf '%s\n' "${errors}" >&2
        die "So bindhole cannot delete all zones. Move these files away, and then start this again."
    fi
    quietly "${BINDHOLED}" --check-delete ||
        die "So bindhole cannot delete all zones. Correct this, and then start this again."
    mapfile -t zones < <(jq -r '.zones[].name' <<<"${answer}")
}

# in_cluster: whether this server shares its zones with others. Only a server of
# a cluster has the state file, and only then is bindholed asked.
in_cluster() {
    local answer
    [[ -e "${state_dir}/cluster/state.json" ]] || return 1
    answer="$(api GET cluster)" || die "So bindhole cannot tell whether it is in a cluster."
    jq -e '.cluster' <<<"${answer}" >/dev/null
}

# leave_cluster comes before the first deletion, which would else reach all
# servers of the cluster.
leave_cluster() {
    api DELETE cluster/membership >/dev/null ||
        die "bindhole stays, as it cannot leave its cluster. Nothing is deleted."
    ok "Left the cluster"
}

# delete_zones leaves this to bindholed, which deletes safely and refuses what someone
# has added by hand.
delete_zones() {
    local zone
    for zone in "${zones[@]}"; do
        # The user chose to delete everything, also zones that clients still
        # ask for.
        if ! api DELETE "zones/${zone}?ignore_guardrails=true"; then
            api POST bind/reconfig || true # BIND must not go on with the deleted ones
            die "bindhole stays, as it cannot delete the zone ${zone}."
        fi
    done
    if quietly "${BINDHOLED}" --remove-include; then
        rm -f "${zone_conf}"
    else
        info "So named.conf goes on to include ${zone_conf}."
    fi
    quietly "${BINDHOLED}" --remove-defaults || info "So named.conf keeps what bindhole closed."
    api POST bind/reconfig || info "If BIND runs, it still has the zones in its memory, until: rndc reconfig"
    rmdir --ignore-fail-on-non-empty "${zone_dir}" 2>/dev/null || true
    ok "Deleted the zones"
}

# Some systems' userdel leaves the group, so it goes separately. A failure does not stop the
# removal, and quietly shows why.
remove_service_users() {
    local user
    for user in "${WEB_USER}" "${SYNC_USER}"; do
        ! getent passwd "${user}" >/dev/null ||
            quietly userdel "${user}" || true
        ! getent group "${user}" >/dev/null ||
            quietly groupdel "${user}" || true
    done
}

remove_program() {
    quietly systemctl disable --now bindholed || true
    # In case bindholed could not take these with it.
    quietly systemctl stop bindholed-sync bindholed-worker bindholed-helper || true
    rm -f /etc/systemd/system/bindholed.service \
        /etc/systemd/system/bindholed-worker.service \
        /etc/systemd/system/bindholed-helper.service \
        /etc/systemd/system/bindholed-sync.service
    systemctl daemon-reload
    rm -f /usr/local/bin/bindhole /usr/local/share/man/man8/bindhole.8 \
        /usr/local/share/bash-completion/completions/bindhole
    rm -rf /usr/lib/bindhole
    remove_service_users
    rm -f "${BINDHOLED}" # at the end, as this script does nothing without it
    ok "Removed bindhole"
}

# delete_state only deletes bindhole's own files: the paths are settings, so someone may
# keep other things there.
delete_state() {
    local dir
    for dir in "${state_dir}/backups" "${state_dir}/deletions"; do
        if [[ -d "${dir}" ]]; then
            find "${dir}" -maxdepth 1 -type f -regextype posix-extended \
                -regex '.*-[0-9]{8}T[0-9]{6}\.[0-9]{6}Z' -delete
            rmdir --ignore-fail-on-non-empty "${dir}"
        fi
    done
    # Locked zones stop --purge. What is left are locks of zones removed by hand.
    if [[ -d "${state_dir}/locks" ]]; then
        find "${state_dir}/locks" -maxdepth 1 -type f -name '*.json' -delete
        rmdir --ignore-fail-on-non-empty "${state_dir}/locks"
    fi
    # What the server shares with its cluster.
    if [[ -d "${state_dir}/cluster" ]]; then
        rm -f "${state_dir}/cluster/state.json"
        rmdir --ignore-fail-on-non-empty "${state_dir}/cluster"
    fi
    # Empty files, one for each zone that there has been.
    if [[ -d "${state_dir}/zone-locks" ]]; then
        find "${state_dir}/zone-locks" -maxdepth 1 -type f -empty -delete
        rmdir --ignore-fail-on-non-empty "${state_dir}/zone-locks"
    fi
    rm -f "${state_dir}/lock" "${state_dir}/defaults.json" "${state_dir}/pending.json" "${token_file}" \
        /etc/bindhole/bindhole.conf
    # The certificate and key, or an ACME client's links to them.
    if [[ -d /etc/bindhole/tls ]]; then
        rm -f /etc/bindhole/tls/fullchain.pem /etc/bindhole/tls/privkey.pem
        rmdir --ignore-fail-on-non-empty /etc/bindhole/tls
    fi
    rmdir --ignore-fail-on-non-empty "${state_dir}" /etc/bindhole
    # It stays if it is the primary group of some user, and groupdel says so.
    ! getent group bindhole >/dev/null || quietly groupdel bindhole || true
    ok "Deleted the backups and the configuration"
}

main() {
    local purge="" unattended="" known=yes shared="" argument
    for argument in "$@"; do
        case "${argument}" in
            --purge) purge=yes ;;
            --yes) unattended=yes ;;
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
    [[ "${EUID}" -eq 0 ]] || die "Run this as root, for example with sudo."
    [[ -n "${unattended}" || -t 0 ]] || die "There is no terminal for questions. To go without them, use --yes."
    [[ -e "${BINDHOLED}" ]] || die "bindhole is not installed, as there is no ${BINDHOLED}."
    find_files || known=""

    if [[ -z "${purge}" ]]; then
        [[ -n "${unattended}" ]] || confirm "Remove bindhole? BIND goes on with all zones." || die "Nothing has changed."
        remove_program
        if [[ -n "${known}" ]]; then
            info "BIND goes on with all zones, so named.conf still includes the first of these files:"
            printf '      %s\n' "${zone_conf}" "${zone_dir}" "${state_dir}" /etc/bindhole
        fi
        exit
    fi

    [[ -n "${known}" ]] || die "So bindhole does not know what to delete."
    find_zones
    if in_cluster; then
        shared=yes
    fi
    if [[ -z "${unattended}" ]]; then
        info "This deletes bindhole, its configuration, all backups, and ${#zones[@]} zones:"
        printf '      %s\n' "${zones[@]:-none}"
        [[ -z "${shared}" ]] || info "This server leaves its cluster first. The others keep their zones."
        confirm "Delete all of that? There is no way back." || die "Nothing has changed."
    fi
    [[ -z "${shared}" ]] || leave_cluster
    delete_zones
    remove_program
    delete_state
}

main "$@"
