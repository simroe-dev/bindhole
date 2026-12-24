#!/bin/bash
# Runs the installer tests. They install and remove BIND and bindhole for real, so they
# only run in a container: make test-installer
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/installer"
if [[ -z "${BINDHOLE_TEST:-}" ]]; then
    echo "The tests change the system that they run on. Start them with: make test-installer" >&2
    exit 1
fi

for _ in {1..120}; do # until systemd has started everything
    case "$(systemctl is-system-running 2>/dev/null)" in
        running | degraded) break ;;
    esac
    sleep 0.5
done

# install.bats has to be the first one, as it needs a system without BIND.
if [[ "$#" -eq 0 ]]; then
    set -- install.bats command.bats online-install.bats uninstall.bats
fi
bats "$@"
