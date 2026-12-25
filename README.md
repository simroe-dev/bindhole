# bindhole

> [!WARNING]
> bindhole is a vibecoded project: its code was written with AI. It is not intended for
> production use.

bindhole manages an authoritative BIND DNS server through a web interface.

Version 1.4.0 is the latest release. It has the daemon with its web UI and REST API, the
installer, the `bindhole` command and the tests. Its releases on GitHub come with binaries for
x86-64.

| Directory    | Contents                                                             |
|--------------|----------------------------------------------------------------------|
| `engine/`    | `bindholed`, the Go daemon with the REST API and the embedded web UI |
| `web/`       | the web UI: Vue 3, TypeScript, Vite, Pinia and Tailwind CSS 4        |
| `installer/` | the bash installer, `bindhole` CLI, systemd units and manpage        |
| `release/`   | the script that packs the files of a release                         |
| `test/`      | BATS tests for the installer, and end-to-end tests in podman         |
| `docs/`      | [REST API, features, settings and development](#documentation)       |

## What it does

With bindhole you can:

- Create, edit and delete zones and records. bindhole edits BIND's zone files with a
  conservative tokenizer that keeps their comments and layout. Every change bumps the SOA
  serial, has to pass `named-checkzone`, and is written atomically with a timestamped
  backup. Supported record types are `A`, `AAAA`, `CAA`, `CNAME`, `DS`, `HTTPS`, `MX`,
  `NAPTR`, `NS`, `PTR`, `SRV`, `SSHFP`, `SVCB`, `TLSA` and `TXT`. Several changes can go
  into one batch, which is applied as a whole or not at all.
- Look through the history of a zone, which lists the records that each change added and
  removed, and restore the zone as it was before any of those changes. This also works for a
  deleted zone.
- Lock the records of one name and type, so they stay as they are until someone unlocks
  them.
- Be stopped before likely mistakes: records that a delegation would hide, `CNAME` records
  left pointing at nothing, and, with the query log on, deletions of records that clients
  still ask for. These [guardrails](docs/features.md#guardrails) can be overridden one change
  at a time.
- Set the name servers and SOA values that new zones get.
- Test what `named` answers for a name right now, to see that a change is live.
- Create a zone from an existing zone file, and download the file of any zone that bindhole
  can edit.
- Edit a safe subset of the `options` in `named.conf`, such as `listen-on`, `allow-query`,
  `allow-transfer`, `recursion` and `rate-limit`. bindhole keeps its zone statements in an include file of
  their own. Every change has to pass `named-checkconf`.
- Keep zone transfers, and BIND's version and host name, [closed by
  default](docs/features.md#closed-by-default), and keep strangers from [using the server to
  look up other names](docs/features.md#recursion).
- Use [TLS](docs/features.md#tls), with a self-signed certificate at first, which an ACME
  client can replace.
- Give people a second password that lets them see everything and change nothing.
- Run several servers as one [cluster](docs/features.md#clusters): they share their zones, DNS
  options and web passwords, and each of them can change these. A zone that you delete with
  bindhole on one of them is deleted on all.
- See the status of BIND, reload it or reconfigure it through `rndc`, and restart it through
  `systemctl`.
- Count the queries that `named` answers, by zone, record type and response code, and per
  hour for the last day.
- Turn the query log of `named` on and off, and read the newest queries, for all zones or
  just one.

The web UI uses session cookies with CSRF protection. The command line (`bindhole status`,
`bindhole zones list` and so on) talks to `bindholed` through local sockets. `status` and
`zones list` also work without `sudo`.

The installer adds BIND if it is missing, sets everything up, and upgrades bindhole later.
It supports Debian 13+, Ubuntu 26.04+, Fedora, and openSUSE Leap 16.0+ and Tumbleweed.

Version 1 does not cover TSIG keys, ACL management, BIND views, DNSSEC or dynamic updates
(nsupdate).

## Installation

You need a server with systemd that runs Debian 13 or later, Ubuntu 26.04 or later, Fedora,
openSUSE Leap 16.0 or later, or openSUSE Tumbleweed. It is fine if BIND is already installed
and has zones of its own.

Install bindhole with one command on the server. It needs no copy of the source:

```bash
curl -fsSL https://github.com/simroe-dev/bindhole/releases/latest/download/online-install.sh | bash
```

Options go after `bash -s --`: `--tls`, `--no-tls`, `--system-ports`, `--yes` and
`--version v1.2.1`.
To read the script before you run it:

```bash
curl -fsSLO https://github.com/simroe-dev/bindhole/releases/latest/download/online-install.sh
```

```bash
bash online-install.sh
```

`online-install.sh` downloads the newest release, checks it against its checksum and runs the
release's installer, with `sudo` if you are not root. The binaries are for x86-64 only. For
other processors, [build bindhole from source](docs/development.md#building-from-source).

The installer asks before it changes anything, also when piped, and then it

- installs BIND, `dig`, `curl`, `jq` and CA certificates with the package manager, if they are
  missing,
- creates `/etc/bindhole/bindhole.conf` with the paths that your system uses for BIND
  (see [Configuration](docs/configuration.md)),
- adds one line to BIND's configuration that includes the file with your zones,
- [closes](docs/features.md#closed-by-default) zone transfers, and BIND telling its version
  and host name, where `named.conf` does not set them,
- starts four [services](docs/configuration.md#services), now and after every reboot:
  `bindholed` serves the web UI as the new user `bindhole-web`, `bindholed-worker` checks the
  logins and changes BIND, `bindholed-helper` does the few things that need all rights of
  root, and `bindholed-sync` sends what the servers of a cluster tell each other, as the new
  user `bindhole-sync`,
- asks for a password for the web UI.

The web UI is then at `https://<address of the server>:8443`. Any machine that can reach the
server can open it, so read the [security notes](#security-notes). Browsers warn about the
self-signed certificate, until you [replace it](docs/features.md#tls).

Port 8080 redirects to 8443. With `--no-tls`, a new installation uses plain HTTP on port
8080 instead. An update leaves this as it is, unless you give it `--tls`. With
`--system-ports`, port 80 takes the place of 8080, and with TLS, port 443 that of 8443. That
also works for an update.

The installer does not touch your firewall. If firewalld is running, as on many Fedora and
openSUSE servers, it prints the commands that open the ports for DNS and the web UI. On
Fedora, BIND also starts out answering queries only from the server itself. To change that,
go to Settings in the web UI and set "Take queries on these IPv4 addresses" and "Answer
queries from" to `any`. BIND goes on looking up names of other zones, but only for the
[networks of the server](docs/features.md#recursion). If nobody needs that, turn it off there.

In a script, `--yes` asks no questions, not even for a password, and
`bindhole password < file` sets it afterwards.

To remove bindhole:

```console
$ sudo bash /usr/lib/bindhole/uninstall.sh
```

BIND goes on serving all zones, with what bindhole closed still closed, and if
[statistics](docs/features.md#statistics) or the [query log](docs/features.md#query-log) were
on, they stay on. With `--purge`, the script also deletes bindhole's zones, backups and
configuration, and removes what it added to `named.conf`. For that, `bindholed` has to be
running and no zone can have a [lock](docs/features.md#locks). It never removes BIND itself, or
zones that you added to `named.conf` yourself. A server of a
[cluster](docs/features.md#clusters) leaves it first, so the others keep the zones.

## Updating

```bash
bindhole update
```

This installs the newest release, after asking. `bindhole -up` does the same. The
configuration, the password, the zones and the ports stay. Nothing updates by itself.

- `bindhole update --check` only shows the installed and the newest version.
- `bindhole update --version v1.2.1` installs that release, also an older one. Releases
  before 1.2.1 have no files to install.
- `bindhole update --yes` asks no questions.

A server with bindhole 1.1.0 or older has no `update` command yet: run the one-line command
of [Installation](#installation) once. An update from 1.0.0 also closes zone transfers, so
[allow your secondary name servers](docs/features.md#closed-by-default) afterwards. An
update from 1.2.3 or older limits [recursion](docs/features.md#recursion) to the networks of
the server, if it was open to everyone, and changes this:

- Zone files of new zones can only be read by root and BIND, not by every user.
- The API takes the token only from programs on the server that do not go through a reverse
  proxy. For others, set `auth.remote_token`.
- With TLS, port 8080 refuses requests to the API instead of redirecting them.
- `bindholed` does not start if others than root can change `bindhole.conf`.

An installation on port 8087 keeps it until you
change `listen`.

An update from 1.3.0 or older changes this:

- The installer stops if `zone_dir` or `state_dir` is a directory that root trusts, such as
  one in `/etc` that is not BIND's. Choose another one, and run it again.
- `bindholed` does not start if the API token file belongs to another user than root.
- `bindholed-worker` sees only what it needs of `/run`. If `named.conf` includes a file
  elsewhere there, or the web certificate links to one, add its directory with
  `BindReadOnlyPaths=` in `systemctl edit bindholed-worker`.

An update from 1.3.1 or older changes this:

- [Guardrails](docs/features.md#guardrails) refuse some changes, also those of scripts, until
  the request has `?ignore_guardrails=true`.
- A new service, `bindholed-sync`, runs as the new user `bindhole-sync`. It only waits unless
  the server joins a [cluster](docs/features.md#clusters).

An update from 1.4.0 or older changes this:

- `bindholed-worker` sees only what it needs of `/var`, `/srv`, `/opt` and a few other folders,
  and on Debian and Ubuntu of `/etc`. If `named.conf` or the web certificate starts to use a
  file in another place later, [run the installer again](docs/configuration.md).
- `bindholed` does not start if `bind.user` is root.
- A zone file that is a link has to lead through directories that only root can change, or
  bindhole neither shows nor changes the zone.
- Each service has a limit on its memory. `bindholed-worker` may use half of the server's.
- Backups of `named.conf` and its parts are named after their whole path, with `@` for `/`,
  like `@etc@bind@named.conf.local-20261222T142501.123456Z`.
- Update all servers of a cluster together. A zone with tens of thousands of records now goes to
  the others in pieces, which a server on 1.4.0 cannot take.

An update trusts GitHub. The checksum finds damaged downloads, not a changed release, and
whoever can publish a release of this repository can run code as root on the servers that
update.

## The bindhole command

| Command               | What it does                                                         |
|-----------------------|----------------------------------------------------------------------|
| `bindhole status`     | shows whether `bindholed` and BIND work                              |
| `bindhole reload`     | makes BIND read its configuration and all zones again                |
| `bindhole reconfig`   | the same, but only for the configuration and new zones; this is fast |
| `bindhole restart`    | restarts BIND after checking the configuration and all zones         |
| `bindhole zones list` | lists the zones that bindhole manages                                |
| `bindhole cluster`    | shares zones with other servers: status, invite, join, remove, leave |
| `bindhole password`   | sets the password for the web UI                                     |
| `bindhole password viewer` | sets a second one, for logins that can change nothing           |
| `bindhole version`    | shows the versions of bindhole and BIND                              |
| `bindhole update`     | updates bindhole to its newest release                               |

The command calls `sudo` by itself when it needs to. (`sudo bindhole` does not work on
openSUSE, because `sudo` there does not look in `/usr/local/bin`.) See `man bindhole` for
more.

The members of the group `bindhole` can run `bindhole status` and `bindhole zones list`
without `sudo`, and get no more than these two show. To add yourself, which counts from your
next login:

```bash
sudo usermod -aG bindhole "$USER"
```

`journalctl --identifier bindholed` shows the messages of all four services.

## Web UI

`bindholed` serves the UI on port 8443, or without TLS on port 8080. Nobody can log in until a
password is set. If you skipped that in the installer, or forgot the password, set one with
`bindhole password`.

The UI saves every change right away, but `named` only serves it after you click **Apply
changes**. Everyone who logs in sees that button until then, also for changes that someone
else or a script has made through bindhole. For files that you change by hand, use **Reload**
on the dashboard.

To delete several records at once or give them another TTL, select them with the boxes on
the left and use the buttons that appear at the bottom. Either all of them change or none
do.

**History** on a zone's page lists its changes, newest first. You can undo any of them,
which also undoes everything that came after it. Deleted zones are on the Zones page. There you
also get the history of a zone whose file bindhole cannot read, for example after a mistake
by hand.

In a reverse zone you can enter addresses: bindhole turns the network `192.0.2.0/24`
into the zone `2.0.192.in-addr.arpa`, and `192.0.2.25` into the name `25` in it.

If a [guardrail](docs/features.md#guardrails) stops a change, the dialog says why, and its
button turns into **Do it anyway**.

**Lock** on a record keeps all records of its name and type as they are, for example the
ones that your mail depends on, until you **Unlock** them. You can give a reason, and anyone
who runs into the lock will see it. See [Locks](docs/features.md#locks) for what a lock
prevents.

**Test a record** on a zone's page asks `named` what it answers right now, so you can see
that a change is live. See [Testing records](docs/features.md#testing-records).

**New zones** in Settings has the name servers and SOA values that a new zone gets. To
import a zone, for example from another server, choose **From a zone file** under **New
zone**. **Export** on a zone's page downloads its file, comments included. See
[Zone files](docs/features.md#zone-files) for what an import accepts.

**Count queries** on the dashboard turns on the [statistics](docs/features.md#statistics):
totals since `named` started, the busiest zones, record types and answers, and a chart of
the last 24 hours. The list of zones and each zone's page then show their counts too.
**Queries** shows the [query log](docs/features.md#query-log), for all zones or just one.

## Documentation

- [REST API](docs/api.md): the requests, tokens and sessions, records, batches and the
  options of `named`.
- [Features in detail](docs/features.md): history and backups, locks, guardrails, defaults
  for new zones, zone files, statistics and the query log.
- [Configuration](docs/configuration.md): the settings in `/etc/bindhole/bindhole.conf`.
- [Development](docs/development.md): how to build, test and release bindhole, all in
  containers.

## Security notes

`bindholed` serves the web UI as the user `bindhole-web`, without rights of root.
`bindholed-worker` listens only on sockets of the server. It checks every login, session and
token, and changes BIND. It can only write where BIND's files and the backups are, runs the
programs of BIND as BIND's user, and cannot reach systemd or other services through `/run`.
It can signal no other processes, reaches no abstract sockets of others, and reads no SSH
keys. For the rest there is `bindholed-helper`, which takes
[a few orders](docs/configuration.md#services) and no others.
So someone who takes over `bindholed` gets
nothing from the worker without a login. But whoever logs in after that does so through
`bindholed`, which could then keep and use the password, and it also has the key of the TLS
certificate.

`bindholed` listens on `0.0.0.0`, on the ports 8080 and 8443, by default. Firewall them, or
set `listen = "127.0.0.1:8080"` in `/etc/bindhole/bindhole.conf` and restart `bindholed`. The
hash of the web password and the API token are in `/etc/bindhole/` (mode 0600, owned by root). Anyone who has the token can do everything that the web UI can,
so `bindholed` takes it only from the server itself, unless `auth.remote_token` is on.
Members of the group `bindhole` see the state of BIND and the list of zones without a
password. After five wrong passwords, a client gets only one attempt every ten seconds.
Passwords are checked one at a time. Only a few logins wait for that, one from each network,
and others are told that `bindholed` is busy. This server itself and addresses that an admin
has logged in from still get in: during a flood of logins, use such an address, or an SSH
tunnel to `localhost` on the server.

bindhole keeps zone transfers, and BIND's version and host name, [closed by
default](docs/features.md#closed-by-default), and [recursion](docs/features.md#recursion)
closed to strangers. `insecure_defaults = true` turns that off.

Browsers can only log in under the server's IP address, its host name, or a local name like
`ns1.local`. This keeps other websites from guessing the password through your browser. To
use another name, such as that of a reverse proxy, add `allowed_hosts = ["dns.example.com"]`
at the top of `bindhole.conf`, before `[auth]`, and restart `bindholed`.

While [statistics](docs/features.md#statistics) are on, every user of the server can read
the counts on `127.0.0.1`, and those include the names of your zones. The
[query log](docs/features.md#query-log) puts the addresses of clients, and what they asked
for, into the server's journal.

Without [TLS](docs/features.md#tls), which an update from 1.2.3 or older leaves off,
`bindholed` speaks plain HTTP. Outside a trusted network, turn TLS on. Or keep port 8080 closed to everyone else, and use an SSH tunnel or a
reverse proxy with TLS. For a tunnel, run `ssh -L 8080:localhost:8080 ns1.example.com` and
open http://localhost:8080. A proxy has to serve bindhole at the root of its host name, not
under a path like `/bindhole/`. Behind a proxy, all clients share one login limit, unless
you name the proxy in [`trusted_proxies`](docs/configuration.md#reverse-proxies).

A self-signed certificate keeps others from reading along. But until browsers trust the
certificate, they cannot tell your server from someone who poses as it.

Every change to a zone file or `named.conf` is written to a temporary file first. If
`named-checkzone` or `named-checkconf` accepts it, an atomic rename puts it in place of the
old file. Timestamped backups go to `/var/lib/bindhole/backups/`.

## License

Copyright (C) 2026 bindhole contributors

bindhole is free software under the [GNU Affero General Public License](LICENSE), either
version 3 of the License, or (at your option) any later version (`AGPL-3.0-or-later`). It
comes without any warranty. If you change bindhole and let others use it over a network,
section 13 of the license requires that you offer them your source code.

---

bindhole is an independent project. It is not affiliated with, derived from, or endorsed by
Pi-hole.
