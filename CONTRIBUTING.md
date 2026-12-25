# Contributing to bindhole

Thanks for your interest in bindhole, a web UI and REST API for managing an authoritative
BIND DNS server. Forks and pull requests are welcome. You do not need permission to fork
bindhole and take it in your own direction.

As the [README](README.md) warns, bindhole was written with AI and is not intended for
production use.

## License

bindhole is free software under the [GNU Affero General Public License](LICENSE), version 3
or (at your option) any later version (`AGPL-3.0-or-later`). By contributing, you agree
that your contribution is licensed under the same terms. You keep the copyright to your
work.

Only send code that you have the right to submit, under terms that are compatible with
`AGPL-3.0-or-later`.

If you run a changed version and let others use it over a network, section 13 of the
license requires that you offer them its source code. This applies to forks as well.

## Pull requests

For a large change, please open an issue first so we can talk about the approach.

Version 1 covers zones and records (with their history, locks, guardrails and zone files),
the defaults for new zones, clusters of servers that share them, the options in `named.conf`,
control through `rndc`, testing records, query statistics, the query log, and installing and
updating from GitHub releases.

## Setup and tests

The host needs only podman (or docker), git and make. Everything else runs in containers,
so please do not add Makefile targets that need toolchains on the host.

| Command               | What it checks                          |
|-----------------------|-----------------------------------------|
| `make test-engine`    | the engine in `engine/`                 |
| `make test-web`       | the web UI in `web/`                    |
| `make web-answers`    | writes the API's answers for the UI     |
| `make lint-engine`    | the engine, with staticcheck            |
| `make lint-shell`     | the shell scripts, with shellcheck      |
| `make test-installer` | the installer in `installer/`           |
| `make e2e`            | the built program, against a real BIND  |
| `make test-release`   | the files of `make dist`, as installed  |
| `make test-upgrade`   | an upgrade from the last release        |
| `make test-vm`        | the services with SELinux, in a machine |
| `make test-race`      | the engine, for data races              |
| `make fuzz`           | parsers and merging, with random input  |
| `make check-vulnerabilities` | known flaws in the dependencies  |
| `make build`          | the full build                          |

Run the ones that concern your change; CI runs all of them. `make test-installer`,
`make e2e`, `make test-upgrade` and `make test-vm` only work with podman, and the last one
needs `/dev/kvm`. To run them on another distribution, name it, as in
`make e2e TEST_IMAGE=fedora:latest`. `make help` lists every target, and
[docs/development.md](docs/development.md) has more.

## Rules for changes

- Add or update tests for every change in behaviour.
- Stability comes before features. Every new version of a zone file or `named.conf` has to
  be validated before it replaces the old one.
- Never pass user input through a shell.
- Be slow to add dependencies, especially in `web/`.
- Add every new setting to `installer/manpages/bindhole.8`.
- Match the surrounding code: gofmt for Go, prettier and eslint for the web UI, and
  shellcheck-clean shell with quoted variables. Use Unix line endings.
- Keep comments brief, and say why rather than what.

[AGENTS.md](AGENTS.md) describes the layout of the code and the rules in more detail.

## Security vulnerabilities

Please report them privately with a GitHub security advisory, not in a public issue.
