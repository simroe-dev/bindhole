# Security policy

bindhole is a web UI and REST API for managing an authoritative BIND DNS server. Its daemon,
`bindholed`, serves them as a user without rights, and a worker that runs as root checks the
logins and edits BIND's files. bindhole was written with AI and is not intended for
production use.

## Reporting a vulnerability

Report security problems privately through GitHub: open the repository, go to the
**Security** tab, and choose **Report a vulnerability**. Never use a public issue or pull
request for this.

Please include:

- the version or commit you tested,
- the distribution you ran it on,
- the steps to reproduce it,
- what an attacker gains.

Leave out real passwords, API tokens and private zone data.

## Supported versions

Only the latest version, currently 1.2.3, gets fixes.

## What to report

For example:

- a way around the login or CSRF protection,
- a way for the web UI's process to get anything from the worker without a login, other than
  the addresses to listen on and the TLS certificate with its key,
- input that runs commands, or writes files that bindhole should not write,
- a way around the `named-checkzone` or `named-checkconf` validation,
- secrets that other users of the server can read,
- a way to get more through the socket of the group `bindhole` than the status and the list
  of zones,
- a way to make `online-install.sh` or `bindhole update` run something that is not a release of this
  repository.

## Known and documented

These are not vulnerabilities:

- `bindholed` listens on `0.0.0.0:8080` by default. Firewall the port, or set `listen` to
  `127.0.0.1:8080`.
- It speaks plain HTTP unless [TLS](docs/features.md#tls) is on. Turn it on, or use an SSH
  tunnel or a reverse proxy with TLS.
- Anyone who has the API token can do everything that the web UI can. From another computer
  it only works with `auth.remote_token`, or through a reverse proxy on the server.
- Members of the group `bindhole` see the state of BIND and the list of zones without a
  password.
- Passwords, sessions and tokens pass through the web UI's process on their way to the
  worker, which checks them. Someone who takes over that process can keep and use those of
  everyone who logs in from then on, and gets the key of the TLS certificate.
- The worker believes what that process says about the address of a client. So it can also
  try passwords without a limit.
- The one-line install and `bindhole update` run a release from GitHub as root. The checksum
  comes from the same release, so it finds damaged downloads, not a changed release. Releases
  cannot be changed once published, but whoever can publish one can run code on the servers
  that update. Nothing updates by itself.
- The password for the development setup under `dev/` is public.

The [README](README.md#security-notes) has more on running bindhole safely.
