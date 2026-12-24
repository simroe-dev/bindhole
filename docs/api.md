# REST API

The web UI uses this API, and scripts can use it too. [History, locks,
guardrails, defaults for new zones, zone files, testing records, rate limiting, statistics and
the query log](features.md) are described on a page of their own.

| Request                                            | Credentials      | What it does                             |
|----------------------------------------------------|------------------|------------------------------------------|
| `POST /api/auth`                                   | none             | log in, start a browser session          |
| `DELETE /api/auth`                                 | session          | log out                                  |
| `GET /api/auth/session`                            | none             | is this browser logged in?               |
| `PUT /api/auth/password`                           | admin or token   | set the web password, end all sessions   |
| `GET /api/info`                                    | session or token | version of bindhole, status of `named`   |
| `GET /api/bind/status`                             | session or token | status of `named`                        |
| `POST /api/bind/reload`                            | admin or token   | `rndc reload`                            |
| `POST /api/bind/reconfig`                          | admin or token   | `rndc reconfig`                          |
| `POST /api/bind/restart`                           | admin or token   | `systemctl restart named`                |
| `GET /api/config/named`                            | session or token | show the options of `named`              |
| `PUT /api/config/named`                            | admin or token   | change some of them                      |
| `GET /api/zones`                                   | session or token | list the zones                           |
| `POST /api/zones`                                  | admin or token   | create a zone                            |
| `GET /api/zone-defaults`                           | session or token | what new zones get                       |
| `PUT /api/zone-defaults`                           | admin or token   | change it                                |
| `GET /api/zones/{zone}`                            | session or token | settings and warnings of a zone          |
| `PUT /api/zones/{zone}`                            | admin or token   | change its SOA record and default TTL    |
| `DELETE /api/zones/{zone}`                         | admin or token   | delete it, but keep a backup             |
| `GET /api/zones/{zone}/records`                    | session or token | list records, also `?name=www&type=A`    |
| `POST /api/zones/{zone}/records`                   | admin or token   | add a record                             |
| `PUT /api/zones/{zone}/records/{id}`               | admin or token   | replace a record, which changes its ID   |
| `DELETE /api/zones/{zone}/records/{id}`            | admin or token   | delete a record                          |
| `POST /api/zones/{zone}/records:batch`             | admin or token   | several record changes, all or none      |
| `GET /api/zones/{zone}/history`                    | session or token | earlier versions of a zone, also deleted |
| `POST /api/zones/{zone}/history/{version}/restore` | admin or token   | put a zone back as it was                |
| `GET /api/deleted-zones`                           | session or token | list deleted zones that have a history   |
| `GET /api/zones/{zone}/file`                       | session or token | download the zone file                   |
| `GET /api/zones/{zone}/answer?name=www&type=A`     | session or token | what `named` answers right now           |
| `GET /api/zones/{zone}/locks`                      | session or token | list the locks of a zone                 |
| `POST /api/zones/{zone}/locks`                     | admin or token   | lock the records of a name and type      |
| `DELETE /api/zones/{zone}/locks?name=www&type=A`   | admin or token   | unlock them                              |
| `GET /api/statistics`                              | session or token | query counts, also `?zone=example.com`   |
| `PUT /api/statistics`                              | admin or token   | turn counting on or off                  |
| `GET /api/querylog`                                | session or token | newest queries, also `?zone=&limit=`     |
| `PUT /api/querylog`                                | admin or token   | turn the query log on or off             |
| `GET /api/cluster`                                 | session or token | servers of the cluster, conflicts        |
| `POST /api/cluster/invite`                         | admin or token   | a join string for one new server         |
| `POST /api/cluster/membership`                     | admin or token   | join a cluster, or show what would change |
| `DELETE /api/cluster/membership`                   | admin or token   | leave the cluster                        |
| `DELETE /api/cluster/members/{id}`                 | admin or token   | remove another server                    |
| `POST /api/cluster/conflicts/{id}/use`             | admin or token   | serve a lost change instead              |
| `DELETE /api/cluster/conflicts/{id}`               | admin or token   | dismiss a conflict, on all servers       |

`POST /api/cluster/join` and `POST /api/cluster/sync` are for the other servers of a cluster.
They need no login, as their messages are sealed with the keys of the servers. The header
`Bindhole-Ticket` shows who sends, before `bindholed` reads the message.

A session is that of the admin, or of a viewer, who can only read, with `GET` requests, and
log out.

`POST /api/auth` answers 429 (`too_many_attempts`) after too many wrong passwords, and 503
(`busy`) while too many other logins wait for their check. Both have a `Retry-After`.

Scripts send the token from [`token_file`](configuration.md), which only root can read.
bindholed takes it only from the server itself. For scripts on other computers, or behind a
reverse proxy, set `remote_token = true` under `[auth]`.

```console
$ token=$(sudo cat /etc/bindhole/token)
$ curl -H "Authorization: Bearer $token" http://localhost:8080/api/info
```

With [TLS](features.md#tls), use `https://localhost:8443`, as the other port refuses requests
to the API. A self-signed certificate is also for `localhost`, so curl can check it with
`--cacert /etc/bindhole/tls/fullchain.pem`.

As root, there is a way without a port, a token or a certificate. JSON goes in through
stdin:

```console
# bindholed --api "GET zones" </dev/null
# echo '{"enabled": true}' | bindholed --api "PUT statistics"
```

Members of the group `bindhole` need no token for `GET /api/info` and `GET /api/zones`.
`bindholed` answers these two, and nothing else, on `/run/bindhole/bindhole.sock`:

```console
$ bindholed --ask zones
```

Both print the answer, and then the HTTP status.

With [`make dev-engine`](development.md), it is in the container:
`podman exec bindholed-dev cat /tmp/bindhole-token`.

Browsers log in with `{"password": "…"}` at `POST /api/auth`, and get a cookie plus a
CSRF token. In such a session, every request other than `GET` must repeat that token in the
`X-CSRF-Token` header; `GET /api/auth/session` returns it again after a page
load. A session ends when it is not used for `session_timeout`, after 24 hours at the
latest, and when `bindholed` restarts. To change the password in a session, send the old
one as well, as `current_password`. With `"role": "viewer"`, the password is that of the
viewer; an empty one removes the viewer. A request with the header `X-Background: 1` does not
count as use of the session.

`GET /api/info` has in `pending` what `named` needs before it uses all changes made through
bindhole: `reload`, `reconfig`, or nothing. In a [cluster](#clusters), `waiting` lists the
zones and options that have changes of other servers, which wait for an apply here.

Errors have the form `{"error": {"key": "unauthorized", "message": "…"}}`.

## Zones and records

```console
$ curl -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"name": "example.com", "records": [
          {"name": "@", "type": "NS", "data": ["ns1"]},
          {"name": "ns1", "type": "A", "data": ["192.0.2.1"]}]}' \
    http://localhost:8080/api/zones
$ curl -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"name": "www", "ttl": 300, "type": "A", "data": ["192.0.2.2"]}' \
    http://localhost:8080/api/zones/example.com/records
```

A new zone needs an `NS` record for itself. `default_ttl` and the fields of `soa`
(`mname`, `rname`, `refresh`, `retry`, `expire`, `minimum`) are optional. Only a
reverse zone like `2.0.192.in-addr.arpa` needs the `rname`, which is the mail
address of the admin with a dot in place of the `@`. The
[defaults for new zones](features.md#defaults-for-new-zones) fill in what is missing,
also the `NS` records if they have name servers.

[Guardrails](features.md#guardrails) refuse changes that look like mistakes, with the error
`guardrail`. `?ignore_guardrails=true` on the same request makes the change anyway.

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
- A record that breaks a [guardrail](features.md#guardrails) has a `problem`, a sentence
  about what is wrong with it.

Comments and the layout of a zone file survive every change, except for a comment
behind a record that you delete. If bindhole is not sure that it reads a file like
BIND does, it refuses to edit it. This concerns files with `$INCLUDE` or
`$GENERATE`, and zones for which `named` has a journal (`example.com.zone.jnl`)
because it changes or signs them itself.

## Several changes at once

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
    http://localhost:8080/api/zones/example.com/records:batch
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
- A batch can change 1000 records. For a zone with 5000 records, that takes a few seconds.

## Options of named

`GET /api/config/named` shows the options that bindhole can edit, and the file that
they are in. An option that is not set is `null`:

```json
{
  "file": "/etc/bind/named.conf.options",
  "options": {
    "allow-query": null,
    "allow-recursion": null,
    "allow-transfer": ["192.0.2.53", "!any"],
    "hostname": "none",
    "listen-on": {"port": null, "addresses": ["any"]},
    "listen-on-v6": {"port": null, "addresses": ["any"]},
    "querylog": null,
    "rate-limit": {"responses_per_second": 10, "log_only": false},
    "recursion": false,
    "server-id": null,
    "version": "none"
  },
  "read_only": {},
  "warnings": [],
  "closed_by_default": ["allow-transfer", "hostname", "version"]
}
```

`PUT` changes the options in the request and leaves the others alone. A `null`
removes an option, except for those in `closed_by_default`, which it closes (here
`version`):

```console
$ curl -X PUT -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"options": {"recursion": false, "allow-transfer": ["none"], "version": null}}' \
    http://localhost:8080/api/config/named
```

`named` uses the new values after the next `POST /api/bind/reconfig`. None of these
options needs a restart. `querylog` is the exception: `named` reads it only when it
starts, so switch the log with [`PUT /api/querylog`](features.md#query-log).

| Option                      | Meaning                                                   | If it is not set                              |
|-----------------------------|-----------------------------------------------------------|-----------------------------------------------|
| `listen-on`, `listen-on-v6` | own addresses and port (`null`: 53) for queries           | all addresses                                 |
| `allow-query`               | who may ask for records                                   | everyone                                      |
| `allow-transfer`            | who may copy whole zones                                  | **everyone** in BIND 9.18, nobody in 9.20     |
| `hostname`                  | answer to a query for the host name; `"none"` for no answer | the real host name                          |
| `server-id`                 | answer to `id.server` and NSID; `"hostname"`, `"none"` or a text | no answer                              |
| `recursion`                 | look up names of other zones for clients?                 | yes, for those in `allow-recursion`           |
| `allow-recursion`           | for whom, see [Recursion](features.md#recursion)          | those in `allow-query`, or if that is not set either, the networks of the server |
| `version`                   | answer to a query for the version; `"none"` for no answer | the real version                              |
| `querylog`                  | log each query, see [Query log](features.md#query-log)               | off, unless `logging` has `category queries`  |
| `rate-limit`                | same answers per second to one network, see [Rate limiting](features.md#rate-limiting) | no limit |

- A list can have addresses, networks like `192.0.2.0/24`, the words `any`, `none`,
  `localhost` and `localnets`, and names of `acl` statements. A `!` in front means
  "not". The first entry that fits a client decides.
- Other entries, like keys, stay in the list, but bindhole cannot add new ones.
- `closed_by_default` has the options that bindhole
  [closes](features.md#closed-by-default) where they are not set. It is empty with
  `insecure_defaults`.
- If a change would let everyone use recursion, and `allow-recursion` is not set, bindhole
  sets it to the [networks of the server](features.md#recursion) in the same change.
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

## Clusters

[Clusters](features.md#clusters) says what servers share; `bindhole cluster` and the Servers
page use these routes.

`POST /api/cluster/invite` answers with `join`, a string for one new server that works once,
for an hour, and `expires`. Its `url` is where others reach this server, by default the
address of the request.

`POST /api/cluster/membership` takes `{"join": "…", "url": "…", "confirm": false}` on the new
server, and answers what joining would change: `replaced` are zones that the cluster has too,
whose records replace the ones here, `added` are zones that only this server has, which all
servers get, and `options` and `passwords` say which settings get the cluster's values. Send
it again with `"confirm": true` to join. The join string holds a secret: pipe it in, as other
users can see the arguments of a command.

`GET /api/cluster` has `cluster`, `false` without one, `removed`, and:

- `members`: `id`, `name`, `url`, `self`, `last_contact`, and `problem`, why the two do not
  sync.
- `waiting`: zones and options that wait for an apply on this server.
- `problems`: by zone or option, why it does not follow the cluster.
- `conflicts`: `id`, `kind` (`records`, `lock`, `settings`, `zone`, `replaced`, `option`,
  `password` or `defaults`), `zone`, `name`, `type`, `option`, the `lost` value and the
  `served` one, the `server` whose change was lost, its `time`, and whether it is `usable`.

`POST /api/cluster/conflicts/{id}/use` makes the lost value a change of this server, with the
usual locks and guardrails, also `?ignore_guardrails=true`. Zones and options need an apply
like other changes.
