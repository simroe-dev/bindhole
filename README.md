# bindhole

> [!WARNING]
> **bindhole is a vibecoded project: its code was written with AI. It is not intended for
> production use.** Forks and pull requests are welcome.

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
- creates `/etc/bindhole/bindhole.conf`, with the paths that the system uses for BIND,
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

BIND keeps serving all zones then, and [statistics](#statistics) and the
[query log](#query-log) stay on if they are. With `--purge`, the script also deletes the zones of
bindhole, its backups, its configuration and the line in `named.conf`; for that,
`bindholed` has to be running, and no zone may have a [lock](#locks). It never removes
BIND, nor zones that you have added to `named.conf` yourself.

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

## Building — containers only

The host needs nothing but **podman** (or docker), git, and make. Go, Node,
shellcheck and BATS all run in containers via the Makefile:

```console
$ make help             # list every target
$ make build            # web/dist embedded into bin/bindholed
$ make test-engine      # gofmt + go vet + go test in a golang container
$ make test-web         # eslint + prettier + vue-tsc + vitest in a node container
$ make lint-shell       # shellcheck over the installer and its tests
$ make test-installer   # installs, upgrades and removes bindhole in a container
$ make e2e              # installs it in a container, and uses it from another one
$ make dev-engine       # engine alone on http://localhost:8087, password: bindhole
$ make dev              # engine :8087 + Vite dev server :5173 for the browser
```

Override the runtime with `make CONTAINER=docker <target>`. That works for all targets but
`make test-installer` and `make e2e`, which need podman, as they start a container with
systemd. Those two use Debian 12, unless you name another system, like
`make e2e TEST_IMAGE=fedora:latest`. Cache volumes (`bindhole-gocache`, `bindhole-gomod`,
`bindhole-nodemodules`) keep repeat runs fast; `make distclean` removes them.

[`.github/workflows/ci.yml`](.github/workflows/ci.yml) is a workflow for GitHub Actions
that runs all of these tests, on every system that the installer supports.
[AGENTS.md](AGENTS.md) describes the layout of the code and the rules for changes.

With `make dev` running, open http://localhost:5173 and log in with the password
`bindhole`. A change in `web/` is visible at once; one in `engine/` needs a
restart. There is no BIND in the container, so you can edit zones, but not apply the
changes. The servers are reachable from this machine only, unless you use
`make DEV_BIND=0.0.0.0 dev`. From another machine, open the IP address of this one,
as Vite refuses other host names than `localhost`.

## Configuration

`bindholed` reads `/etc/bindhole/bindhole.conf` when it starts. After a change:
`systemctl restart bindholed`. The file must exist, but every key is optional. These
are the defaults:

```toml
listen = "0.0.0.0:8087"             # web UI and REST API; "[::]:8087" adds IPv6
state_dir = "/var/lib/bindhole"     # has the backups of changed files, and the locks
keep_versions = 0                   # backups of each file that stay; 0: all

[auth]
password_hash = ""                  # argon2id; while empty, web login is off
token_file = "/etc/bindhole/token"  # API token, created on the first start
session_timeout = "30m"             # for a browser session that is not used

[bind]
rndc = "/usr/sbin/rndc"
rndc_key = ""                       # key file for rndc -k; empty: rndc decides
checkzone = "/usr/bin/named-checkzone"
checkconf = "/usr/bin/named-checkconf"
service = "named"                   # the systemd unit for a restart
named_conf = "/etc/bind/named.conf"
zone_conf = "/etc/bind/named.conf.bindhole"  # gets a statement for each new zone
zone_dir = "/etc/bind/zones"        # has a file example.com.zone for example.com
serial = "date"                     # like 2026121500; or "increment": 1, 2, 3, ...
statistics_port = 58053             # where named serves statistics, on 127.0.0.1
```

A misspelled key is an error, so that a typo cannot leave the API open by
accident.

The paths are those of Debian and Ubuntu. On openSUSE and Fedora, the installer writes
these into the file:

```toml
[bind]
named_conf = "/etc/named.conf"
zone_conf = "/etc/named.conf.bindhole"
zone_dir = "/var/lib/named/bindhole"    # on Fedora: /var/named/bindhole
```

bindhole keeps the `zone` statements in a file of its own, `zone_conf`. `named.conf` has to
include it. The installer adds this line, on Debian and Ubuntu to
`/etc/bind/named.conf.local`. If you change `zone_conf`, change the line as well.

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
whoever it stops sees that. See [Locks](#locks) for what it stops.

**New zone** can make a zone **from a zone file**, such as one of another server.
**Export** on the page of a zone downloads its file, with comments. See
[Zone files](#zone-files) for what an import takes.

**Count queries** on the dashboard turns on the [statistics](#statistics): totals since
`named` started, the busiest zones, record types and answers, and a chart of the last 24
hours. The list of zones and the page of a zone then show their counts. **Queries** shows
the [query log](#query-log), of all zones or of one.

## REST API

| Request                                            | Credentials      | What it does                             |
|----------------------------------------------------|------------------|------------------------------------------|
| `POST /api/auth`                                   | none             | log in, start a browser session          |
| `DELETE /api/auth`                                 | session          | log out                                  |
| `GET /api/auth/session`                            | none             | is this browser logged in?               |
| `PUT /api/auth/password`                           | session or token | set the web password, end all sessions   |
| `GET /api/info`                                    | session or token | version of bindhole, status of `named`   |
| `GET /api/bind/status`                             | session or token | status of `named`                        |
| `POST /api/bind/reload`                            | session or token | `rndc reload`                            |
| `POST /api/bind/reconfig`                          | session or token | `rndc reconfig`                          |
| `POST /api/bind/restart`                           | session or token | `systemctl restart named`                |
| `GET /api/config/named`                            | session or token | show the options of `named`              |
| `PUT /api/config/named`                            | session or token | change some of them                      |
| `GET /api/zones`                                   | session or token | list the zones                           |
| `POST /api/zones`                                  | session or token | create a zone                            |
| `GET /api/zones/{zone}`                            | session or token | settings and warnings of a zone          |
| `PUT /api/zones/{zone}`                            | session or token | change its SOA record and default TTL    |
| `DELETE /api/zones/{zone}`                         | session or token | delete it, but keep a backup             |
| `GET /api/zones/{zone}/records`                    | session or token | list records, also `?name=www&type=A`    |
| `POST /api/zones/{zone}/records`                   | session or token | add a record                             |
| `PUT /api/zones/{zone}/records/{id}`               | session or token | replace a record, which changes its ID   |
| `DELETE /api/zones/{zone}/records/{id}`            | session or token | delete a record                          |
| `POST /api/zones/{zone}/records:batch`             | session or token | several record changes, all or none      |
| `GET /api/zones/{zone}/history`                    | session or token | earlier versions of a zone, also deleted |
| `POST /api/zones/{zone}/history/{version}/restore` | session or token | put a zone back as it was                |
| `GET /api/deleted-zones`                           | session or token | list deleted zones that have a history   |
| `GET /api/zones/{zone}/file`                       | session or token | download the zone file                   |
| `GET /api/zones/{zone}/locks`                      | session or token | list the locks of a zone                 |
| `POST /api/zones/{zone}/locks`                     | session or token | lock the records of a name and type      |
| `DELETE /api/zones/{zone}/locks?name=www&type=A`   | session or token | unlock them                              |
| `GET /api/statistics`                              | session or token | query counts, also `?zone=example.com`   |
| `PUT /api/statistics`                              | session or token | turn counting on or off                  |
| `GET /api/querylog`                                | session or token | newest queries, also `?zone=&limit=`     |
| `PUT /api/querylog`                                | session or token | turn the query log on or off             |

Scripts send the token from `token_file`, which only root can read:

```console
$ token=$(sudo cat /etc/bindhole/token)
$ curl -H "Authorization: Bearer $token" http://localhost:8087/api/info
```

With `make dev-engine`, it is in the container:
`podman exec bindholed-dev cat /tmp/bindhole-token`.

Browsers log in with `{"password": "…"}` at `POST /api/auth`, and get a cookie plus a
CSRF token. In such a session, every request other than `GET` must repeat that token in the
`X-CSRF-Token` header; `GET /api/auth/session` returns it again after a page
load. A session ends when it is not used for `session_timeout`, after 24 hours at the
latest, and when `bindholed` restarts. To change the password in a session, send the old
one as well, as `current_password`.

Errors have the form `{"error": {"key": "unauthorized", "message": "…"}}`.

### Zones and records

```console
$ curl -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"name": "example.com", "records": [
          {"name": "@", "type": "NS", "data": ["ns1"]},
          {"name": "ns1", "type": "A", "data": ["192.0.2.1"]}]}' \
    http://localhost:8087/api/zones
$ curl -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"name": "www", "ttl": 300, "type": "A", "data": ["192.0.2.2"]}' \
    http://localhost:8087/api/zones/example.com/records
```

A new zone needs an `NS` record for itself. `default_ttl` and the fields of `soa`
(`mname`, `rname`, `refresh`, `retry`, `expire`, `minimum`) are optional. Only a
reverse zone like `2.0.192.in-addr.arpa` needs the `rname`, which is the mail
address of the admin with a dot in place of the `@`.

`named` serves a change after the next `POST /api/bind/reload`. For a new or
deleted zone, `POST /api/bind/reconfig` is enough, and faster. But if you create
a zone again that you have just deleted, `named` needs the reload. bindhole adds and
removes the `zone` statements itself, but only in its own file. If you wrote a
statement somewhere else, remove it before you delete the zone.

The `data` of a record is what follows the type in a zone file, as a list of
strings:

| Type                 | `data`                                                            |
|----------------------|-------------------------------------------------------------------|
| `A`, `AAAA`          | address                                                           |
| `CNAME`, `NS`, `PTR` | name                                                              |
| `MX`                 | preference, name                                                  |
| `SRV`                | priority, weight, port, name                                      |
| `CAA`                | flags, tag, value                                                 |
| `TXT`                | one or more texts without quotes; long ones are split             |
| `HTTPS`, `SVCB`      | priority, name, then any number of parameters like `port=443`     |
| `TLSA`               | usage, selector, matching type, data in hex                       |
| `SSHFP`              | algorithm, fingerprint type, fingerprint in hex                   |
| `DS`                 | key tag, algorithm, digest type, digest in hex                    |
| `NAPTR`              | order, preference, flags, services, regexp (without quotes), name |

- Names work as in a zone file: `www` is in the zone, `www.example.net.` with a
  dot at the end is a full name, and `@` is the zone itself. bindhole does not
  accept `www.example.net` without the dot, as that would mean
  `www.example.net.example.com.`.
- Without a `ttl`, a record has the default TTL of the zone. All records with the
  same name and type share one TTL, so a new one takes that of the others, and
  setting a TTL changes it for all of them.
- In `HTTPS`, `SVCB` and `NAPTR` records, the name can be `.`. A parameter is a
  key like `no-default-alpn`, or `key=value` without spaces, quotes or
  backslashes in the value.
- bindhole checks that a digest in a `TLSA`, `SSHFP` or `DS` record is as long as
  its type says. BIND takes any length in a `TLSA` record.
- A `DS` record goes next to the `NS` records of a delegation. BIND 9.20 refuses
  one without them, BIND 9.18 does not.
- Records of other types, and records written in a way that bindhole cannot
  write back, are in the list as well, marked with `read_only`.

Comments and the layout of a zone file survive every change, except for a comment
behind a record that you delete. If bindhole is not sure that it reads a file like
BIND does, it refuses to edit it. This concerns files with `$INCLUDE` or
`$GENERATE`, and zones for which `named` has a journal (`example.com.zone.jnl`)
because it changes or signs them itself.

### Several changes at once

`POST /api/zones/{zone}/records:batch` makes a list of changes as one. If one of them
fails, or `named` would not load the result, none is made. The zone gets one new serial,
and one entry in its history.

```console
$ curl -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"changes": [
          {"action": "upsert", "records": [
            {"name": "www", "ttl": 300, "type": "A", "data": ["192.0.2.3"]},
            {"name": "www", "ttl": 300, "type": "A", "data": ["192.0.2.4"]}]},
          {"action": "create",
           "record": {"name": "shop", "type": "CNAME", "data": ["www"]}}]}' \
    http://localhost:8087/api/zones/example.com/records:batch
```

| `action`  | Other fields   | What it does                                          |
|-----------|----------------|-------------------------------------------------------|
| `create`  | `record`       | adds a record                                         |
| `replace` | `id`, `record` | changes a record                                      |
| `delete`  | `id`           | deletes a record                                      |
| `upsert`  | `records`      | makes these the only records with their name and type |

- The changes apply in the order of the list. An `id` is that of the record before the
  batch, and a record can be in only one change.
- The records of an `upsert` need the same name, type and TTL. Without a `ttl`, they
  get the default of the zone. No other change can be about that name and type. An
  upsert of what is there already changes nothing, so a script can safely repeat it.
- The answer is `{"records": [...]}`, with the records that were added or changed.
  An error message starts with the number of its change, like `Change 2: …`.
- A batch can change 1000 records. It takes longer the larger the zone is: 100 changes
  of a zone with 1000 records take about a second.

### Options of named

`GET /api/config/named` shows the options that bindhole can edit, and the file that
they are in. An option that is not set is `null`:

```json
{
  "file": "/etc/bind/named.conf.options",
  "options": {
    "allow-query": null,
    "allow-transfer": ["192.0.2.53", "!any"],
    "listen-on": {"port": null, "addresses": ["any"]},
    "listen-on-v6": {"port": null, "addresses": ["any"]},
    "querylog": null,
    "recursion": false,
    "version": "none"
  },
  "read_only": {},
  "warnings": []
}
```

`PUT` changes the options in the request and leaves the others alone. A `null`
removes an option:

```console
$ curl -X PUT -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"options": {"recursion": false, "allow-transfer": ["none"], "version": null}}' \
    http://localhost:8087/api/config/named
```

`named` uses the new values after the next `POST /api/bind/reconfig`. None of these
options needs a restart. `querylog` is the exception: `named` reads it only when it
starts, so switch the log with [`PUT /api/querylog`](#query-log).

| Option                      | Meaning                                                   | If it is not set                              |
|-----------------------------|-----------------------------------------------------------|-----------------------------------------------|
| `listen-on`, `listen-on-v6` | own addresses and port (`null`: 53) for queries           | all addresses                                 |
| `allow-query`               | who may ask for records                                   | everyone                                      |
| `allow-transfer`            | who may copy whole zones                                  | **everyone** in BIND 9.18, nobody in 9.20     |
| `recursion`                 | look up names of other zones for clients?                 | yes, for the networks of the server           |
| `version`                   | answer to a query for the version; `"none"` for no answer | the real version                              |
| `querylog`                  | log each query, see [Query log](#query-log)               | off, unless `logging` has `category queries`  |

- A list can have addresses, networks like `192.0.2.0/24`, the words `any`, `none`,
  `localhost` and `localnets`, and names of `acl` statements. A `!` in front means
  "not". The first entry that fits a client decides.
- Other entries, like keys, stay in the list, but bindhole cannot add new ones.
- What bindhole cannot edit is in `read_only`, for example several `listen-on`
  statements. `warnings` has what `named-checkconf` says about the configuration.

Here, too, comments and the layout survive, except for a comment behind an option
that you remove. bindhole finds the `options` statement by following the `include`
statements from `named_conf`. It skips those without a full path. If it cannot
follow an `include` inside of `options`, an option could be set there. Then only
the options that are set elsewhere can be edited, and not `listen-on` and
`listen-on-v6`.

`POST /api/bind/restart` first checks the configuration and all zones, and refuses
the restart if `named` might not come back.

### Locks

A lock keeps the records of one name and type as they are, like record set protection
in Route 53. It is there against mistakes, not against people: whoever can change a
zone can also remove its locks.

```console
$ curl -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"name": "@", "type": "MX", "comment": "the mail of the company"}' \
    http://localhost:8087/api/zones/example.com/locks
```

- A locked name and type does not need to have records. Then nobody can add some, so a
  name can be kept free.
- Whatever would change locked records fails with the error `record_locked`: a change,
  also in a batch, a restore of a version that has them differently, and a change of the
  default TTL if one of them has no TTL of its own.
- A zone with locks cannot be deleted. The `SOA` record cannot be locked.
- The `comment`, one line of up to 256 bytes, is optional. It is in the error message.
- In the list of records, a locked one has a `lock`. `GET …/locks` answers with
  `{"locks": [...]}`, also with those of names without records. To unlock, send the
  `name` and `type` of a lock in a `DELETE` request.
- Locks are in `locks/` in the `state_dir`, not in the zone file. So a restore does not
  bring back or remove one, and bindhole cannot stop what you change in a file by hand.

### Zone files

`POST /api/zones` also takes the text of a zone file, as `file` next to the `name`, and
nothing else:

```console
$ jq -n --rawfile file example.com.zone '{name: "example.com", $file}' |
    curl -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d @- http://localhost:8087/api/zones
```

bindhole reads the SOA record, the default TTL and the records, checks them like those
that you add yourself, and writes the zone file anew. So comments and the layout of the
upload are lost. The new serial is higher than the one in the file, for the sake of
secondary servers. An import fails, and creates nothing, for a file

- with a directive other than `$ORIGIN` and `$TTL`, such as `$INCLUDE` or `$GENERATE`,
- with a record that bindhole cannot write, which includes other types than those above,
- with two TTLs for the same name and type,
- without an SOA record or an `NS` record for the zone itself,
- with a name outside the zone,
- or larger than 1 MiB.

`GET /api/zones/{zone}/file` answers with the zone file as it is on the server.

### Statistics

`PUT /api/statistics` with `{"enabled": true}` lets `named` count queries. bindhole adds
`zone-statistics yes` to each of its `zone` statements, also of new zones, and a
`statistics-channels` statement that answers only on the server itself, at
`statistics_port`. All of that goes into `zone_conf`, not into `named.conf`, and `false`
removes it again, with every `zone-statistics yes` in that file. Other values, like
`full`, stay.

```console
$ curl -X PUT -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"enabled": true}' http://localhost:8087/api/statistics
$ curl -H "Authorization: Bearer $token" http://localhost:8087/api/statistics
```

```json
{
  "enabled": true,
  "since": "2026-12-22T14:05:12Z",
  "queries": 1520,
  "types": {"A": 1210, "AAAA": 310},
  "responses": {"NOERROR": 1400, "NXDOMAIN": 120},
  "zones": {"example.com": {"queries": 900, "nxdomain": 12, "types": {"A": 900}}},
  "history": [{"time": "2026-12-22T15:00:00Z", "queries": 41}]
}
```

- The counts are those since `named` started, at `since`.
- `history` has the queries of each five minutes of the last 24 hours, of all zones, or
  with `?zone=` of one. bindhole keeps it in memory, so it starts anew when `bindholed`
  restarts.
- bindhole counts the zones that it manages. Others show up once you set
  `zone-statistics` for them.
- If `named` gives no counts, the answer says why in `error`, and has only `enabled` and
  `history`.
- Other programs on the server can read the channel as well. BIND serves XML and JSON
  there, so Prometheus' `bind_exporter` should work with
  `--bind.stats-url http://127.0.0.1:58053/`; that is not tested.

### Query log

`PUT /api/querylog` with `{"enabled": true}` sets `querylog yes` in the options of
`named.conf`, so that the log stays on after a restart, and tells the running `named`
with `rndc querylog on`. `false` turns it off.

`GET /api/querylog` answers with the newest queries of the last 24 hours, from the
journal of the system:

```json
{
  "enabled": true,
  "queries": [{"time": "2026-12-22T15:04:05Z", "client": "192.0.2.7",
               "name": "www.example.com", "type": "A", "flags": "-E(0)K"}]
}
```

`?zone=example.com` keeps those for names in that zone, and `?limit=` takes 1 to 1000
queries; without it, there are 200.

- The log has the address of each client and what it asked for. Treat it like other
  personal data.
- Logging every query costs time on a busy server, and journald drops messages of a
  service that writes very many, by default after some ten thousand in 30 seconds.
- If a `logging` statement of your own sends the category `queries` elsewhere, like to a
  file, bindhole shows no queries.

### Backups

Before each change of a zone file or of `named.conf`, the old file goes to
`/var/lib/bindhole/backups/`. A name has the zone, or the file of `named.conf`, and the
time in UTC, like `example.com-20261222T142501.123456Z`. Only root can read them.

bindhole keeps all of them. To keep only the newest ones of each file, set
`keep_versions`. Apart from that, only `uninstall.sh --purge` deletes them.

The history of a zone is made of its backups. A restore is a change like any other: the
zone gets a new serial, as secondary servers ignore older data, `named-checkzone` checks
it, and the file that it replaces goes to the backups. A change that you make by hand is
not a version of its own. It shows as part of the last change by bindhole before it.

`GET /api/zones/{zone}/history` answers with `deleted` and `versions`, the newest first.
A version is the zone until a change: its `id`, its `serial`, the time of the change in
`replaced`, the records that the change `added` and `removed`, whether it changed the
`settings`, and whether it was the `deletion` of the zone. It has the newest 50 versions. If `more` is true, there are older ones: add
`?before=` with the `id` of the last one to get them.

bindhole cannot restore a backup of `named.conf`. Copy it over the file that it belongs
to, check it with `named-checkconf`, and run `bindhole reconfig`.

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

With [statistics](#statistics) on, every user of the server can read the counts, which
include the names of your zones, on `127.0.0.1`.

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
