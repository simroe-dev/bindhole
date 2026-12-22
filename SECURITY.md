# Security policy

bindhole is a web UI and REST API that manages an authoritative BIND DNS server. Its
daemon, `bindholed`, runs as root and edits BIND's files. It was written with AI and is
not intended for production use.

## Reporting a vulnerability

Report security problems privately through GitHub: open the repository, go to the
**Security** tab, and choose **Report a vulnerability**. Never report a security problem
in a public issue or pull request.

Please include:

- the version or commit you tested,
- the distribution you ran it on,
- the steps to reproduce it,
- what an attacker gains.

Leave out real passwords, API tokens and private zone data.

## Supported versions

Only the latest version gets fixes. The current version is 1.0.0. There are no ready-made
binaries.

## What to report

For example:

- a way around the login or CSRF protection,
- input that runs commands, or writes files that bindhole should not write,
- a way around the `named-checkzone` or `named-checkconf` validation,
- secrets that other users of the server can read.

## Known and documented

These are not vulnerabilities:

- `bindholed` listens on `0.0.0.0:8087` by default. Firewall the port, or set `listen` to
  `127.0.0.1:8087`.
- It speaks plain HTTP. Use an SSH tunnel or a reverse proxy with TLS.
- Whoever has the API token can do everything that the web UI can do.
- The password of the development setup under `dev/` is public.

The [README](README.md#security-notes) has more on running bindhole safely.
