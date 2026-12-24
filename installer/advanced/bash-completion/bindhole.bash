# shellcheck shell=bash
# Tab completion for the bindhole command.

_bindhole() {
    local words=""
    case "${COMP_CWORD} ${COMP_WORDS[1]}" in
        "1 "*) words="help password reconfig reload restart status update version zones" ;;
        "2 zones") words="list" ;;
        "2 update") words="--check --version --yes --tls --system-ports" ;;
        "2 password") words="viewer" ;;
    esac
    mapfile -t COMPREPLY < <(compgen -W "${words}" -- "${COMP_WORDS[COMP_CWORD]}")
}
complete -F _bindhole bindhole
