#!/bin/sh
# Stand-in for rndc in the unit tests. It notes its arguments, one per line,
# and then does what the test asks for in the environment.
printf '%s\n' "$@" >"$FAKE_RNDC_ARGS"
[ -z "$FAKE_RNDC_STDOUT" ] || cat "$FAKE_RNDC_STDOUT"
[ -z "$FAKE_RNDC_STDERR" ] || cat "$FAKE_RNDC_STDERR" >&2
[ -z "$FAKE_RNDC_HANG" ] || sleep 60
exit "${FAKE_RNDC_EXIT:-0}"
