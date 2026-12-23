#!/usr/bin/env bats
# Tests online-install.sh, which installs and updates bindhole from releases,
# and `bindhole update`. It downloads from releases of its own here, at file://
# URLs. Each test goes on with the server as the one before has left it.

# shellcheck source=test/installer/helpers.bash
source "${BATS_TEST_DIRNAME}/helpers.bash"

# In /tmp, as AppArmor on some hosts keeps curl from reading files elsewhere.
releases="/tmp/releases"
tarball="bindhole-linux-amd64.tar.gz"

# make_release VERSION BINARY: a release, as `make dist` makes them.
make_release() {
    bash "${BATS_TEST_DIRNAME}/../../release/package.sh" "$1" "$2" \
        "${releases}/download/$1"
}

# latest VERSION: makes VERSION the newest release.
latest() {
    mkdir -p "${releases}/latest/download"
    cp "${releases}/download/$1/"{VERSION,online-install.sh} \
        "${releases}/latest/download/"
}

setup_file() {
    rm -rf "${releases:?}"
    make_release v0.0.0-test "${BATS_TEST_DIRNAME}/../../bin/test/bindholed"
    make_release v9.9.9-test "${BATS_TEST_DIRNAME}/../../bin/test/newer/bindholed"
    latest v0.0.0-test
    copy_release
    if [[ -e /usr/lib/bindhole/uninstall.sh ]]; then
        bash /usr/lib/bindhole/uninstall.sh --purge --yes
    fi
}

# The updates restart bindholed more often than systemd allows in 10 seconds.
forget_starts() { systemctl reset-failed bindholed 2>/dev/null || true; }

setup() { forget_starts; }

teardown_file() { forget_starts; } # uninstall.bats goes on with bindholed

# one_line [OPTION]...: runs online-install.sh as `curl ... | sudo bash` does.
one_line() {
    curl -fsSL "file://${releases}/latest/download/online-install.sh" |
        BINDHOLE_RELEASES="file://${releases}" bash -s -- "$@"
}

update() { BINDHOLE_RELEASES="file://${releases}" bindhole update "$@"; }

# newer A B: whether online-install.sh takes version A to be newer than B.
newer() {
    bash -c 'source "$1"
        is_newer "$2" "$3"' - "${release}/installer/online-install.sh" "$@"
}

@test "A release candidate comes before its release" {
    check 0 newer v1.2.0 v1.2.0-rc1
    check 1 newer v1.2.0-rc1 v1.2.0
    check 0 newer v1.2.0-rc2 v1.2.0-rc1
    check 0 newer v1.10.0 v1.9.0
    check 1 newer v1.2.0 v1.2.0
    check 0 newer v1.1.0-3-gabc1234 v1.1.0 # a build from source after 1.1.0
    check 0 newer v1.2.0 dev
}

@test "online-install.sh explains itself, and refuses what is not a release" {
    check 0 one_line --help
    has "Usage: bash online-install.sh"
    check 2 one_line --nonsense
    check 1 one_line --version ../v1.2.0
    has "This is not a version"
    check 1 one_line --version v9.9.8
    has "Could not download"
    [[ ! -e /usr/local/bin/bindholed ]]
}

@test "Without a terminal, it needs --yes" {
    check 1 one_line
    has "Downloading bindhole v0.0.0-test" "use --yes"
    [[ ! -e /usr/local/bin/bindholed ]]

    check 0 one_line --yes
    has "Installed bindhole v0.0.0-test" "bindhole password"
    check 0 systemctl is-active bindholed
    cmp /usr/lib/bindhole/online-install.sh \
        "${releases}/download/v0.0.0-test/online-install.sh"
}

@test "Piped, it asks its questions on the terminal" {
    bash /usr/lib/bindhole/uninstall.sh --purge --yes
    check 0 on_terminal "curl -fsSL file://${releases}/latest/download/online-install.sh |
        BINDHOLE_RELEASES=file://${releases} bash" \
        "Go on?" "y" "New password" "correct horse" "The same again" "correct horse"
    has "This installs bindhole" "The password is set"
    [[ "$(login "correct horse")" == 200 ]]
}

@test "bindhole update installs a newer release, and keeps the rest" {
    local before copy="/tmp/releases-of-someone"
    create_zone example.com
    latest v9.9.9-test
    # A copy of their own: here, AppArmor lets curl read only the files of its user.
    rm -rf "${copy:?}"
    cp -R "${releases}" "${copy}"
    chown -R someone "${copy}"
    check 0 sudo -u someone env "BINDHOLE_RELEASES=file://${copy}" \
        /usr/local/bin/bindhole update --check
    has "bindhole v0.0.0-test is installed. The newest release is v9.9.9-test." \
        "bindhole update"
    [[ "$(bindholed --version)" == v0.0.0-test ]]

    before="$(everything)"
    check 0 update --yes
    has "Installed bindhole v9.9.9-test" "Kept /etc/bindhole/bindhole.conf" \
        "1 zone with 2 records"
    [[ "$(bindholed --version)" == v9.9.9-test ]]
    [[ "$(everything)" == "${before}" ]]
    [[ "$(login "correct horse")" == 200 ]]
}

@test "It does not update without a newer release" {
    check 0 env "BINDHOLE_RELEASES=file://${releases}" bindhole -up
    has "bindhole v9.9.9-test is the newest release."
    has_no "Downloading"

    latest v0.0.0-test
    check 0 update --yes
    has "bindhole v9.9.9-test is newer than v0.0.0-test" "--version v0.0.0-test"
    check 0 one_line --yes
    has "is newer than"
    [[ "$(bindholed --version)" == v9.9.9-test ]]
    latest v9.9.9-test
}

@test "--version goes back, and a failed installer says how" {
    check 0 update --version v0.0.0-test --yes
    [[ "$(bindholed --version)" == v0.0.0-test ]]
    check 0 update --yes
    [[ "$(bindholed --version)" == v9.9.9-test ]]

    save /etc/bindhole/bindhole.conf
    echo "nonsense" >>/etc/bindhole/bindhole.conf
    check 1 update --version v0.0.0-test --yes
    has "The installer of bindhole v0.0.0-test ended with an error." \
        "bindhole update --version v9.9.9-test"
    restore /etc/bindhole/bindhole.conf
    check 0 systemctl restart bindholed
}

@test "A download that does not match its checksum changes nothing" {
    local file="${releases}/download/v9.9.9-test/${tarball}" before
    before="$(everything; bindholed --version)"
    save "${file}"
    echo >>"${file}"
    check 1 update --version v9.9.9-test --yes
    has "does not match its checksum"
    has_no "Installed bindhole"
    [[ "$(everything; bindholed --version)" == "${before}" ]]
    restore "${file}"
}

@test "It passes the web options on, even without a newer release" {
    check 0 update --yes
    has "Installed bindhole v9.9.9-test"
    check 0 update --tls --yes
    [[ "$(bindholed --get tls)" == true ]]
}
