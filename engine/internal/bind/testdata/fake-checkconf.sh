#!/bin/sh
# Stands in for named-checkconf in the tests and in `make dev-engine`. It follows
# include statements, and finds every configuration good, unless a file is missing
# or contains "reject me", or a zone is there twice. A file with "warn me" gets a
# warning. It expects "include" and "zone" at the start of a line.
list=
case $1 in
-l) list=1 && shift ;;
-z) shift ;;
esac
if [ "$#" != 1 ]; then
    echo "usage: named-checkconf [-l | -z] file" >&2
    exit 1
fi
awk -v list="$list" -v root="$1" '
function fail(message) {
    print message
    exit 1
}
function scan(file, where,    line, n, state, name) {
    while ((state = (getline line < file)) > 0) {
        n++
        if (line ~ /reject me/) fail(file ":" n ": unknown option '\''reject me'\''")
        if (line ~ /warn me/) print file ":" n ": option '\''warn me'\'' is deprecated"
        if (line ~ /^[ \t]*include "/) {
            split(line, words, "\"")
            name = words[2]
            scan(name, file ":" n ": parsing failed")
        }
        if (line ~ /^[ \t]*zone "/) {
            split(line, words, "\"")
            name = words[2]
            if (name in seen)
                fail(file ":" n ": zone '\''" name "'\'': already exists previous definition: " seen[name])
            seen[name] = file ":" n
            zones = zones name " IN _default primary\n"
        }
    }
    if (state < 0) fail(where ": file not found")
    close(file)
}
BEGIN {
    scan(root, "open: " root)
    if (list) printf "%s", zones
}'
