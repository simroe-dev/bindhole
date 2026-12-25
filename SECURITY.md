# Security policy

bindhole is a web UI and REST API for managing an authoritative BIND DNS server, or a cluster
of them. Its daemon,
`bindholed`, serves them as a user without rights, a worker checks the logins and edits BIND's
files, and a small helper does what needs all rights of root. bindhole was written with AI and is not intended for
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

Only the latest version, currently 1.4.0, gets fixes.

## What to report

For example:

- a way around the login or CSRF protection,
- a way for the web process to get anything from the worker without a login, other than
  the TLS certificate with its key,
- a way for the worker to read what its unit hides from it, to write outside of the
  directories of BIND and the backups, or to have something run as root,
- input that runs commands, or writes files that bindhole should not write,
- a way around the `named-checkzone` or `named-checkconf` validation,
- secrets that other users of the server can read,
- a way to get more through the socket of the group `bindhole` than the status and the list
  of zones,
- a way to join a cluster without one of its join strings, or to read or change anything
  through the routes for other servers without the key of a server of the cluster,
- a way to make `online-install.sh` or `bindhole update` run something that is not a release of this
  repository.

## Known and documented

These are not vulnerabilities:

- `bindholed` listens on `0.0.0.0` by default, on the ports 8080 and 8443. Firewall them, or
  set `listen` to `127.0.0.1:8080`.
- Installations from before 1.3, and those with `--no-tls`, speak plain HTTP until
  [TLS](docs/features.md#tls) is on. Turn it on, or use an SSH tunnel or a reverse proxy with
  TLS.
- The worker can change the configuration of BIND, and with it what BIND does as its own user.
  That includes plugins that `named.conf` tells BIND, or a check at its start, to load.
- The installer reads `named.conf` to decide what the worker sees of the system, and the worker
  can change that file. So someone who takes over the worker can name folders there, which the
  unit opens to it from the next update on.
- Anyone who has the API token can do everything that the web UI can. From another computer
  it only works with `auth.remote_token`, or through a reverse proxy on the server that adds
  none of the usual headers.
- Members of the group `bindhole` see the state of BIND and the list of zones without a
  password.
- Passwords, sessions and tokens pass through the web process on their way to the
  worker, which checks them. Someone who takes over that process can keep and use those of
  everyone who logs in from then on, and gets the key of the TLS certificate.
- The worker believes what that process says about the address of a client. So it can also
  try passwords without a limit.
- The one-line install and `bindhole update` run a release from GitHub as root. The checksum
  comes from the same release, so it finds damaged downloads, not a changed release. Releases
  cannot be changed once published, but whoever can publish one can run code on the servers
  that update. Nothing updates by itself.
- The password for the development setup under `dev/` is public.
- A server of a [cluster](docs/features.md#clusters) can change everything that the cluster
  shares, on all servers, including the web passwords. Only let servers join that you trust
  like your own.
- Whoever has a join string can join with it within its hour, so pass it on safely.
- A removed server keeps its copy of the zones and password hashes. Change the passwords after
  removing one that you no longer trust.

The [README](README.md#security-notes) has more on running bindhole safely.
