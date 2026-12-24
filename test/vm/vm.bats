#!/usr/bin/env bats
# What only a machine with a kernel of its own can show: make test-vm

BATS_TEST_DIRNAME="${BATS_TEST_DIRNAME%/*}/installer"
# shellcheck source=test/installer/helpers.bash
source "${BATS_TEST_DIRNAME}/helpers.bash"

setup_file() { reinstall; }

@test "Other machines reach the web UI, but the worker reaches no other machine" {
    make_stranger
    check 0 in_stranger curl --silent --insecure --max-time 10 https://10.99.0.1:8443/api/auth/session
    has '"valid":false'

    # Nothing listens there: without a limit, the answer comes at once.
    # shellcheck disable=SC2016
    local try='timeout 3 bash -c ">/dev/tcp/10.99.0.2/9"; echo "exit $?"'
    check 0 bash -c "${try}"
    has "exit 1"
    check 0 in_worker "${try}"
    has "exit 124"
    ip link delete to-stranger
    ip netns delete stranger
}

@test "SELinux has nothing against bindhole" {
    create_zone selinux.test
    check 0 bindhole reload
    check 0 bindhole restart
    [[ "$(dig @127.0.0.1 +short ns1.selinux.test A)" == 192.0.2.1 ]]
    api DELETE zones/selinux.test >/dev/null
    run ausearch --input-logs --message AVC --start boot
    [[ "${output}" == *"<no matches>"* ]] || {
        # Others in this small machine may well be denied something.
        run grep -E 'comm="(bindholed|named|named-check|rndc|dig|journalctl)' <<<"${output}"
        [[ -z "${output}" ]] || { echo "${output}"; return 1; }
    }
}

@test "systemd finds little to complain about in the services" {
    local service exposure
    for service in bindholed bindholed-worker bindholed-helper bindholed-sync; do
        run systemd-analyze security --no-pager "${service}"
        exposure="$(sed -nE 's/.*Overall exposure level.*: ([0-9.]+) .*/\1/p' <<<"${output}")"
        echo "# ${service}: ${exposure}" >&3
        [[ "${exposure%.*}" -lt 5 ]]
    done
}
