#!/bin/sh
# Stand-in for dig in the unit tests. It notes its arguments, one per line,
# and then prints and returns what the test asks for in the environment.
printf '%s\n' "$@" >"$FAKE_DIG_ARGS"
[ -z "$FAKE_DIG_STDOUT" ] || cat "$FAKE_DIG_STDOUT"
exit "${FAKE_DIG_EXIT:-0}"
