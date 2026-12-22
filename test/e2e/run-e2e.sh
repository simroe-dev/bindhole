#!/bin/bash
# Uses bindhole as a whole: it installs what `make build` has built on one machine, with the
# BIND of a distribution, and uses that from another machine. Both are containers on a
# network of their own, and the first one runs systemd. Start this with: make e2e
set -euo pipefail

if [[ -z "${CONTAINER:-}" ]]; then
    echo "Start this with: make e2e" >&2
    exit 1
fi
read -ra container <<<"${CONTAINER}"
read -ra options <<<"${TEST_OPTIONS}"
src="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
network="bindhole-e2e"
server="bindhole-e2e-server"
client="bindhole-e2e-client"
password="correct horse"

clean_up() {
    "${container[@]}" rm -f "${server}" "${client}" >/dev/null 2>&1 || true
    "${container[@]}" network rm "${network}" >/dev/null 2>&1 || true
}

on_server() { "${container[@]}" exec "${server}" "$@"; }

"${container[@]}" build --build-arg BASE="${TEST_IMAGE}" -t "${server}" "${src}/test/installer"
"${container[@]}" build -t "${client}" "${src}/test/e2e"

clean_up # what is left if somebody has killed this script
trap clean_up EXIT
"${container[@]}" network create "${network}" >/dev/null
"${container[@]}" run -d --name "${server}" --network "${network}" "${options[@]}" \
    -v "${src}":/src:ro,z "${server}" >/dev/null

echo "==> installing bindhole on ${TEST_IMAGE}"
for _ in {1..120}; do # until systemd has started everything
    case "$(on_server systemctl is-system-running 2>/dev/null)" in
        running | degraded) break ;;
    esac
    sleep 0.5
done
on_server bash /src/installer/install.sh --yes
"${container[@]}" exec -i "${server}" bindhole password <<<"${password}"

echo "==> using it from another machine"
address="$("${container[@]}" inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "${server}")"
if ! "${container[@]}" run --rm --name "${client}" --network "${network}" -v "${src}/test/e2e":/e2e:ro,z \
    -e SERVER="${address}" -e PASSWORD="${password}" "${client}" bats /e2e/client.bats; then
    echo "==> the messages of bindholed, and the warnings of BIND"
    on_server journalctl --no-pager --unit bindholed
    on_server journalctl --no-pager --unit named --priority warning
    exit 1
fi

# The last change brought this address, so only the backup from the deletion can have it.
echo "==> looking for the backup of the deleted zone"
if ! on_server grep --recursive --fixed-strings "10.9.8.8" /var/lib/bindhole/backups; then
    echo "There is none."
    exit 1
fi
