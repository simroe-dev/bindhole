# bindhole

> [!WARNING]
> **bindhole is a vibecoded project: its code was written with AI. It is not intended for
> production use.**

> Manage an **authoritative BIND DNS server** through a web interface.

**Status: version 1.0.0,** the first release. It has the daemon with its web UI and REST
API, the installer, the `bindhole` command and the tests. There are no ready-made binaries,
so you build bindhole yourself.

| Directory    | What lives here                                              |
|--------------|--------------------------------------------------------------|
| `engine/`    | `bindholed` — Go daemon: REST API + embedded web UI          |
| `web/`       | Vue 3 + TypeScript + Vite + Pinia + Tailwind CSS 4 UI        |
| `installer/` | bash installer, `bindhole` CLI, systemd unit, manpages       |
| `test/`      | BATS installer tests + podman end-to-end suite               |
| `docs/`      | [REST API, features, settings and development](#documentation) |

## What it does

- **Zones & records** — full CRUD over BIND zone files through a conservative
  tokenizer/editor that preserves comments and layout, auto-bumps the SOA
  serial, validates every change with `named-checkzone`, and writes atomically
  with timestamped backups. It edits `A`, `AAAA`, `CAA`, `CNAME`, `DS`, `HTTPS`,
  `MX`, `NAPTR`, `NS`, `PTR`, `SRV`, `SSHFP`, `SVCB`, `TLSA` and `TXT` records.
  Several changes can go together in one batch: all of them, or none.
- **History** — lists the changes of a zone with the records that they added and
  removed, and restores the zone as it was before any of them, also a deleted zone.
- **Locks** — keep the records of one name and type as they are, until someone
  unlocks them.
- **Zone files** — a new zone can come from an existing zone file, and each zone
  that bindhole can edit can be downloaded as one.
- **named.conf** — manages one dedicated include file for zone statements and
  edits a safe subset of `options` (`listen-on`, `allow-query`,
  `allow-transfer`, `recursion`, …), gated by `named-checkconf`.
- **BIND control** — status / reload / reconfig through `rndc`, restart
  through `systemctl`.
- **Statistics** — how many queries `named` answers, for which zones, record
  types and response codes, and per hour for the last day.
- **Query log** — turns the query log of `named` on and off, and shows the newest
  queries, also those of one zone.
- **Web UI + REST API** — session-cookie auth with CSRF protection for the
  browser; bearer-token auth for the CLI (`bindhole status`, `zones list`, …).
- **Installer** — installs BIND if it is missing, sets up everything, and upgrades
  bindhole later. For Debian 12+, Ubuntu 22.04+, Fedora and openSUSE.

Explicitly **not** in v1: TSIG keys, ACL management, BIND views, DNSSEC,
dynamic updates (nsupdate).

## Installation

bindhole runs on a server with systemd and one of these systems: Debian 12 or later,
Ubuntu 22.04 or later, Fedora, openSUSE Leap or Tumbleweed. BIND may already be installed,
with zones of its own.

Build it on a machine with podman, and copy it to the server. Both machines need the same
kind of processor, and only x86-64 has been tested so far:

```console
$ make build
$ tar -czf bindhole.tar.gz --transform 's,^,bindhole/,' bin/bindholed installer LICENSE
$ scp bindhole.tar.gz ns1.example.com:
```

Then start the installer on the server:

```console
$ tar -xzf bindhole.tar.gz
$ sudo bash bindhole/installer/install.sh
```

It asks before it changes anything, and then it

- installs BIND, `curl` and `jq` with the package manager, if they are missing,
- creates `/etc/bindhole/bindhole.conf`, with the paths that the system uses for BIND
  (see [Configuration](docs/configuration.md)),
- adds one line to the configuration of BIND, which includes the file with your zones,
- starts the service `bindholed`, now and after every reboot,
- asks for a password for the web UI.

After that, the web UI is at `http://<address of the server>:8087`. Every machine that can
reach the server can open it, so read the [security notes](#security-notes).

The installer does not change a firewall. Where firewalld runs, as on many servers with
Fedora or openSUSE, it shows the commands that open the ports for DNS and the web UI. On
Fedora, BIND also only answers queries from the server itself at first. To change that, set
"Take queries on these IPv4 addresses" and "Answer queries from" to `any` in the web UI,
under Settings.

For an **upgrade**, do the same with the new version. The configuration, the password and
the zones stay. In a script, `install.sh --yes` asks no questions, and
`bindhole password < file` sets the password.

To **remove** bindhole:

```console
$ sudo bash /usr/lib/bindhole/uninstall.sh
```

BIND keeps serving all zones then, and [statistics](docs/features.md#statistics) and the
[query log](docs/features.md#query-log) stay on if they are. With `--purge`, the script
also deletes the zones of bindhole, its backups, its configuration and the line in
`named.conf`; for that, `bindholed` has to be running, and no zone may have a
[lock](docs/features.md#locks). It never removes BIND, nor zones that you have added to
`named.conf` yourself.

## The bindhole command

| Command               | What it does                                                         |
|-----------------------|----------------------------------------------------------------------|
| `bindhole status`     | shows whether `bindholed` and BIND work                              |
| `bindhole reload`     | lets BIND read its configuration and all zones again                 |
| `bindhole reconfig`   | the same, but only for the configuration and new zones; this is fast |
| `bindhole restart`    | restarts BIND, after a check of the configuration and all zones      |
| `bindhole zones list` | lists the zones that bindhole manages                                |
| `bindhole password`   | sets the password of the web UI                                      |
| `bindhole version`    | shows the versions of bindhole and BIND                              |

The command calls `sudo` itself if it needs it. (`sudo bindhole` does not work on openSUSE,
where `sudo` does not look into `/usr/local/bin`.) For more, see `man bindhole`.

`journalctl -u bindholed` shows the messages of the daemon.

## Web UI

`bindholed` serves the UI on port 8087. There is no login without a password. If you
skipped it in the installer, or forgot it, set one with `bindhole password`.

The UI saves every change at once, but `named` serves it only after **Apply
changes**. This button appears after a change that you made in the same browser. For
other changes, for example those of a script, there is **Reload** on the dashboard.

To delete several records at once, or to give them another TTL, select them with the
boxes on the left, and use the buttons that then appear at the bottom. Either all of
them change, or none.

**History** on the page of a zone lists its changes, the newest first. Each of them can
be undone, together with all that came after it. Deleted zones are on the Zones page.

In a reverse zone you can enter addresses: bindhole turns the network `192.0.2.0/24`
into the zone `2.0.192.in-addr.arpa`, and `192.0.2.25` into the name `25` in it.

**Lock** on a record keeps all records of its name and type as they are, for example
those that your mail depends on, until you **Unlock** them. A lock can say why, and
whoever it stops sees that. See [Locks](docs/features.md#locks) for what it stops.

**New zone** can make a zone **from a zone file**, such as one of another server.
**Export** on the page of a zone downloads its file, with comments. See
[Zone files](docs/features.md#zone-files) for what an import takes.

**Count queries** on the dashboard turns on the
[statistics](docs/features.md#statistics): totals since `named` started, the busiest zones,
record types and answers, and a chart of the last 24 hours. The list of zones and the page
of a zone then show their counts. **Queries** shows the
[query log](docs/features.md#query-log), of all zones or of one.

## Documentation

- [REST API](docs/api.md): the requests, tokens and sessions, records, batches and the
  options of `named`.
- [Features in detail](docs/features.md): history and backups, locks, zone files,
  statistics and the query log.
- [Configuration](docs/configuration.md): the settings in `/etc/bindhole/bindhole.conf`.
- [Development](docs/development.md): how to build and test bindhole, all in containers.

## Security notes

`bindholed` runs as root on the BIND host and listens on `0.0.0.0:8087` by
default. Firewall the port or set `listen = "127.0.0.1:8087"` in
`/etc/bindhole/bindhole.conf`, and then restart `bindholed`. The web password hash and the
CLI bearer token live in `/etc/bindhole/` (mode 0600, root-owned). Whoever has the token
can do everything that the web UI can do. After five wrong passwords, a client has only one
attempt every ten seconds.

Browsers may only log in under the server's IP address, its host name, or a local name like
`ns1.local`. This keeps other websites from guessing the password through your browser. For
another name, such as one of a reverse proxy, add `allowed_hosts = ["dns.example.com"]` at
the top of `bindhole.conf`, before `[auth]`, and restart `bindholed`.

With [statistics](docs/features.md#statistics) on, every user of the server can read the
counts, which include the names of your zones, on `127.0.0.1`. The
[query log](docs/features.md#query-log) puts the addresses of clients, and what they asked
for, into the journal of the server.

`bindholed` speaks plain HTTP. Outside a trusted network, use an SSH tunnel or
a reverse proxy with TLS, and keep port 8087 closed for others. A tunnel is
`ssh -L 8087:localhost:8087 ns1.example.com`, and then the web UI is at
http://localhost:8087. A proxy has to serve bindhole at the root of its host name, not
under a path like `/bindhole/`. Behind a proxy, all clients share one login limit.

Every zone-file and `named.conf` write is validate-before-commit: temp file →
`named-checkzone`/`named-checkconf` → atomic rename, with timestamped backups
in `/var/lib/bindhole/backups/`.

## License

Copyright (C) 2026 bindhole contributors

bindhole is free software under the [GNU Affero General Public License](LICENSE), either
version 3 of the License, or (at your option) any later version (`AGPL-3.0-or-later`). It
comes without any warranty. If you change bindhole and let others use it over a network,
section 13 of the license requires that you offer them your source code.

---

bindhole is an independent project — not affiliated with, derived from, or endorsed by Pi-hole.
