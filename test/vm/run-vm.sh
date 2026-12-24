#!/bin/bash
# Tests bindhole in a virtual machine with SELinux enforcing. It needs /dev/kvm, 1.5 GB of
# memory and 5 GB of disk. Start this with: make test-vm
set -euo pipefail

if [[ -z "${CONTAINER:-}" ]]; then
    echo "Start this with: make test-vm" >&2
    exit 1
fi
read -ra container <<<"${CONTAINER}"
src="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
image="bindhole-vm"
log="${src}/bin/test/vm.log"

# start STEP ENFORCING: runs the machine until it turns itself off.
start() {
    # shellcheck disable=SC2016 # the script runs in the container
    "${container[@]}" run --rm --name "${image}" --device /dev/kvm \
        --mount "type=image,source=${image},destination=/image" -v "${image}":/work \
        -e STEP="$1" -e ENFORCING="$2" docker.io/library/debian:trixie sh -c '
            set -e
            apt-get update -qq >/dev/null
            apt-get install -qq -y --no-install-recommends e2fsprogs qemu-system-x86 >/dev/null 2>&1
            if [ "$STEP" = relabel ]; then
                rm -f /work/disk && truncate -s 4G /work/disk && mke2fs -q -t ext4 -d /image /work/disk
            fi
            exec timeout 1200 qemu-system-x86_64 -enable-kvm -cpu host -smp 2 -m 1100 \
                -nographic -no-reboot -nic none -kernel /image/vmlinuz \
                -drive file=/work/disk,format=raw,if=virtio \
                -append "root=/dev/vda rw console=ttyS0 quiet selinux=1 enforcing=$ENFORCING vm.step=$STEP"
        '
}

clean_up() {
    "${container[@]}" rm -f "${image}" >/dev/null 2>&1 || true
    "${container[@]}" volume rm "${image}" >/dev/null 2>&1 || true
}

"${container[@]}" build -f "${src}/test/vm/Dockerfile" -t "${image}" "${src}"
clean_up # leftovers of a killed run
trap clean_up EXIT
echo "==> giving the files their labels"
start relabel 0 | tee "${log}"
grep -q "vm: labels are set" "${log}"
echo "==> testing with SELinux enforcing"
start test 1 | tee "${log}"
grep -q "vm: all tests passed" "${log}"
