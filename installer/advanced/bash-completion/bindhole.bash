# shellcheck shell=bash
# Completes the commands of bindhole with the TAB key.

_bindhole() {
    local words=""
    case "${COMP_CWORD} ${COMP_WORDS[1]}" in
        "1 "*) words="help password reconfig reload restart status version zones" ;;
        "2 zones") words="list" ;;
    esac
    mapfile -t COMPREPLY < <(compgen -W "${words}" -- "${COMP_WORDS[COMP_CWORD]}")
}
complete -F _bindhole bindhole
