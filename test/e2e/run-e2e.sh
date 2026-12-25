#!/bin/bash
# Tests bindhole as a whole: installs the build of `make build` with a distribution's
# BIND, and uses it from another container. Start this with: make e2e
# With RELEASE, a folder with the files of a release, it installs those as users do:
# make test-release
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
viewer_password="only looking around"

clean_up() {
    "${container[@]}" rm -f "${server}" "${client}" >/dev/null 2>&1 || true
    "${container[@]}" network rm "${network}" >/dev/null 2>&1 || true
}

on_server() { "${container[@]}" exec "${server}" "$@"; }

"${container[@]}" build --build-arg BASE="${TEST_IMAGE}" -t "${server}" "${src}/test/installer"
"${container[@]}" build -t "${client}" "${src}/test/e2e"

clean_up # leftovers of a killed run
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
# Without TLS, as the client below knows only the address, and no certificate for it.
if [[ -n "${RELEASE:-}" ]]; then
    on_server bash /src/test/e2e/install-release.sh "/src/${RELEASE}"
else
    on_server bash /src/installer/install.sh --yes --no-tls
fi
"${container[@]}" exec -i "${server}" bindhole password <<<"${password}"

echo "==> using it from another machine"
address="$("${container[@]}" inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "${server}")"
if ! "${container[@]}" run --rm --name "${client}" --network "${network}" -v "${src}/test/e2e":/e2e:ro,z \
    -e SERVER="${address}" -e PASSWORD="${password}" "${client}" bats /e2e/client.bats; then
    echo "==> the messages of bindholed, and the warnings of BIND"
    on_server journalctl --no-pager --unit bindholed --unit bindholed-worker --unit bindholed-helper
    on_server journalctl --no-pager --unit named --priority warning
    exit 1
fi

echo "==> using the web UI, without a browser"
"${container[@]}" exec -i "${server}" bindhole password viewer \
    <<<"${viewer_password}"
# With the packages of make test-web, and so with its volume.
if ! "${container[@]}" run --rm --name "${client}" --network "${network}" \
    -v "${src}":/src:z -v "${NODEMOD_VOL}":/src/web/node_modules -w /src/web \
    -e BINDHOLE_SERVER="http://${address}:8080" \
    -e BINDHOLE_PASSWORD="${password}" \
    -e BINDHOLE_VIEWER_PASSWORD="${viewer_password}" \
    "${NODE_IMAGE}" sh -c "${NPM_CI} && npm run test:real"; then
    on_server journalctl --no-pager --unit bindholed --unit bindholed-worker --unit bindholed-helper
    exit 1
fi

# client.bats added this address right before it deleted the zone.
echo "==> looking for the backup of the deleted zone"
if ! on_server grep --recursive --fixed-strings "10.9.8.99" /var/lib/bindhole/backups; then
    echo "There is none."
    exit 1
fi
