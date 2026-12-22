#!/bin/sh
# Stand-in for journalctl in the unit tests. It notes its arguments, one per
# line, and then does what the test asks for in the environment.
printf '%s\n' "$@" >"$FAKE_JOURNAL_ARGS"
[ -z "$FAKE_JOURNAL_STDOUT" ] || cat "$FAKE_JOURNAL_STDOUT"
[ -z "$FAKE_JOURNAL_STDERR" ] || cat "$FAKE_JOURNAL_STDERR" >&2
exit "${FAKE_JOURNAL_EXIT:-0}"
