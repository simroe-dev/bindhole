# shellcheck shell=bash
# bindhole reload, bindhole reconfig, bindhole restart

control_bind() {
    api POST "bind/$1" || return
    case "$1" in
        reload) ok "BIND has read its configuration and all zones again." ;;
        reconfig) ok "BIND has read its configuration again." ;;
        restart) ok "BIND has restarted." ;;
    esac
}
