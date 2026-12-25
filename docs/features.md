# Features in detail

What these do, in the web UI and in the [REST API](api.md).

## History and backups

Before each change of a zone file or of `named.conf`, the old file goes to
`/var/lib/bindhole/backups/`. A name has the zone, or the path of a file of `named.conf` with
`@` for `/`, and the time in UTC, like `example.com-20261222T142501.123456Z` or
`@etc@bind@named.conf.local-20261222T142501.123456Z`. Only root can read them. Backups of
`named.conf` from 1.4.0 and before have the name of the file alone.

bindhole keeps the newest 100 of each file. [`keep_versions`](configuration.md) changes that,
and without it, as in a `bindhole.conf` from before 1.3, bindhole keeps all of them.
`uninstall.sh --purge` deletes them.

The history of a zone is made of its backups. A restore is a change like any other: the
zone gets a new serial, as secondary servers ignore older data, `named-checkzone` checks
it, and the file that it replaces goes to the backups. A change that you make by hand is
not a version of its own. It shows as part of the last change by bindhole before it.

`GET /api/zones/{zone}/history` answers with `deleted` and `versions`, the newest first.
A version is the zone until a change: its `id`, its `serial`, the time of the change in
`replaced`, the records that the change `added` and `removed`, whether it changed the
`settings`, and whether it was the `deletion` of the zone. It has the newest 50 versions.
If `more` is true, there are older ones: add `?before=` with the `id` of the last one to
get them.

If bindhole cannot read the zone file any more, `broken` says why, and the newest version is
`unreadable`: bindhole cannot tell what changed. A restore then replaces the file.
[Locks](#locks) hold against the records as bindhole last saw them, and cannot be removed
while the file is broken: if a version would change them, repair the file by hand.

bindhole cannot restore a backup of `named.conf`. Copy it over the file that it belongs
to, check it with `named-checkconf`, and run `bindhole reconfig`.

## Locks

A lock keeps the records of one name and type as they are, like record set protection
in Route 53. It is there against mistakes, not against people: whoever can change a
zone can also remove its locks.

```console
$ curl -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"name": "@", "type": "MX", "comment": "the mail of the company"}' \
    http://localhost:8080/api/zones/example.com/locks
```

- A locked name and type does not need to have records. Then nobody can add some, so a
  name can be kept free.
- Whatever would change locked records fails with the error `record_locked`: a change,
  also in a batch, a restore of a version that has them differently, and a change of the
  default TTL if one of them has no TTL of its own.
- So does a new delegation, which is `NS` records at a locked name or above it: `named`
  would then refer clients elsewhere for that name instead of answering.
- A zone with locks cannot be deleted. The `SOA` record cannot be locked.
- The `comment`, one line of up to 256 bytes, is optional. It is in the error message.
- In the list of records, a locked one has a `lock`. `GET …/locks` answers with
  `{"locks": [...]}`, also with those of names without records. To unlock, send the
  `name` and `type` of a lock in a `DELETE` request.
- Locks are in `locks/` in the `state_dir`, not in the zone file. So a restore does not
  bring back or remove one, and bindhole cannot stop what you change in a file by hand.

## Guardrails

bindhole stops a change that looks like a mistake, much like the change guardrails of
Route 53:

- **Hidden records**: a record at or below a delegation, or a delegation over records that are
  there already. `named` would refer clients to the other servers instead of answering with
  them. The `NS` and `DS` records of the delegation and the addresses of its name servers, the
  glue, are fine.
- **A `CNAME` pointing at nothing**: a change that takes away the last record of a name that a
  `CNAME` record of the zone points to. A name that a wildcard or a delegation answers is fine.
- **Records that clients still ask for**: a change, also the deletion of a zone, that takes away
  all records of a name and type that the [query log](#query-log) has recent queries for. As in
  Route 53, a record is in use for 15 minutes and its TTL after a query, for an hour at most.
  Queries from the server itself do not count, as **Test a record** sends one. Without the query
  log, bindhole cannot tell. If it cannot read the journal, or finds more lines than it reads
  and none of them counts, it asks you to confirm the change.

The web UI says why, and offers **Do it anyway**. The API refuses the change with the error
`guardrail`; send the request again with `?ignore_guardrails=true` to make it anyway:

```console
$ curl -X DELETE -H "Authorization: Bearer $token" \
    "http://localhost:8080/api/zones/example.com/records/$id?ignore_guardrails=true"
```

The rules check changes of records, also in batches and restores, and the deletion of a zone;
new zones and imports only for hidden records. A restore of a deleted zone, or of one that
bindhole cannot read, is not checked. [Locks](#locks) hold whatever the request says.
`uninstall.sh --purge` deletes zones that are still queried, too.

A record that breaks the first or second rule, after **Do it anyway**, an edit by hand or
from before these rules, has a warning sign in the list of records. Point at it, or tap it, to
read why. A record that is gone cannot show that clients still ask for it. In the API, such a
record has a `problem` with the same text.

## Defaults for new zones

**New zones** in Settings, or `PUT /api/zone-defaults`, sets what a new zone gets where its
form or request says nothing, much like a reusable delegation set in Route 53:

- name servers, with their full names. The first one is the primary name server in the SOA
  record. One in the new zone needs an address, which the form asks for.
- the mail address of the admin,
- the default TTL, and the refresh, retry, expire and negative TTL of the SOA record.

The zones that there are keep theirs, and an import takes what the file has.

```console
$ curl -X PUT -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"name_servers": ["ns1.example.net.", "ns2.example.net."]}' \
    http://localhost:8080/api/zone-defaults
```

Only the fields in the request change. An empty `name_servers` removes them.

## Zone files

`POST /api/zones` also takes the text of a zone file, as `file` next to the `name`, and
nothing else:

```console
$ jq -n --rawfile file example.com.zone '{name: "example.com", $file}' |
    curl -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d @- http://localhost:8080/api/zones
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

## Testing records

**Test a record** on the page of a zone, or `GET /api/zones/{zone}/answer?name=www&type=A`,
asks `named` what it answers for a name of the zone right now. So it shows whether a change
is live: one that is saved but not applied is not in the answer yet.

```json
{
  "server": "127.0.0.1:53",
  "status": "NOERROR",
  "authoritative": true,
  "records": [{"name": "www.example.com.", "ttl": 300, "type": "A", "data": "192.0.2.2"}],
  "authority": []
}
```

- `name` is written as in a record: `www`, a full name with a dot at the end, or `@` for the
  zone itself. `type` is one that bindhole edits, or `SOA`.
- Without records, `authority` has what `named` sends instead: the `SOA` record if the name or
  the type does not exist, or the `NS` records of a delegation, with `authoritative` false.
- bindhole asks with `dig` over TCP, from the server itself, at an address in `listen-on`. So
  it sees what `named` answers this server, which `allow-query` or a view can make differ from
  what others get. The query is counted and logged like any other.
- If `named` does not answer, the error is `no_answer`.

## Closed by default

At every start, `bindholed` closes what `named.conf` leaves to BIND: where the `options` do
not set them, it adds `allow-transfer { none; };`, `version none;` and `hostname none;`, and
makes BIND use them. It never changes a value that is set.

- Without them, BIND 9.18 gives whole zones to anyone (9.20 does not), and anyone can ask
  BIND for its version and host name with queries like `version.bind`. `version none` also
  closes `authors.bind`. To `id.server` and NSID, BIND answers nothing unless told to.
- **Secondary name servers cannot copy your zones** until you list them under "Give copies
  of whole zones to" in Settings. A `zone` or `view` that sets `allow-transfer` itself still
  wins.
- To change one of them, use Settings or the API: `allow-transfer`, `version`, `hostname`
  and `server-id`. Removing one of the first three closes it again.

### Recursion

Recursion is when BIND looks up names of other zones for a client. An authoritative server
does not need it, and one that does it for everyone gets used to flood others with its
answers. Without an `allow-recursion`, BIND does it for all who may ask, so
`allow-query { any; };` alone makes such an open resolver of a server.

- Where that would happen, `bindholed` adds `allow-recursion { localnets; localhost; };`, at
  its start and with each change of the options. That is what BIND does on its own while
  `allow-query` is not set either. A list that you set stays, and so does an
  `allow-query-cache`, which BIND takes in its place.
- To let other networks use it, list them under "Look up names of other zones only for" in
  Settings. If nobody needs it, turn recursion off there.
- If everyone can use it all the same, because you said so or through an `include` that
  `bindholed` cannot read, Settings shows a warning. It does not look into a `view` or an
  `acl`.

### Turning it off

To keep BIND's own defaults instead, set this in `/etc/bindhole/bindhole.conf` and restart
`bindholed`:

```toml
[bind]
insecure_defaults = true
```

`bindholed` then also removes what it has added before, but nothing that you set. An
`allow-recursion` stays as well, since without it everyone might use the server: to remove
it, empty the field in Settings. `bindholed` notes what it added in
`/var/lib/bindhole/defaults.json`. `uninstall.sh --purge` removes the same, and a plain
uninstall leaves BIND closed. An option that `bindholed` cannot edit, for example because of
an `include` that it cannot read, stays as it is, with a warning in its log.

## TLS

A new installation uses TLS, unless the installer runs with `--no-tls`. An upgrade changes
nothing. To turn it on then, run `install.sh --tls`, or set `tls = true` in
`/etc/bindhole/bindhole.conf` and restart `bindholed`.

- The web UI and the API are then on port 8443, the [`tls_port`](configuration.md), at the
  same address as `listen`. Port 8080 only answers with a `307` redirect to it, and refuses
  requests to the API, as a script would otherwise send its password without TLS first.
- `install.sh --system-ports` uses port 80 in place of 8080, and with TLS port 443 in place
  of 8443. If another program, like a web server, has one of them, the installer changes
  nothing in `bindhole.conf` and stops.
- A firewall has to allow both ports.

The certificate is `/etc/bindhole/tls/fullchain.pem`, with its chain, and its key is
`/etc/bindhole/tls/privkey.pem`. If neither file exists, `bindholed` creates a self-signed
certificate that is valid for 825 days, for the host name, the names in `allowed_hosts`,
`localhost` and the addresses of the server. Browsers warn about it. With only one of the
two files, `bindholed` does not start, and leaves that file as it is.

An ACME client can replace both files. With certbot, link them to its live files:

```console
$ sudo ln -sf /etc/letsencrypt/live/ns1.example.com/fullchain.pem /etc/bindhole/tls/
$ sudo ln -sf /etc/letsencrypt/live/ns1.example.com/privkey.pem /etc/bindhole/tls/
```

With acme.sh, give `--install-cert` these two paths as `--fullchain-file` and `--key-file`.

- `bindholed` reads changed files within ten seconds, without a restart. While only one
  of them fits, it keeps the old pair.
- `bindholed-worker` sees only [some folders](configuration.md), certbot's
  `/etc/letsencrypt` among them. If the certificate or key links to another place, such as
  `/etc/ssl/private`, run the installer again after you make the link.
- Browsers can only log in under names that `bindholed` knows. So add the name of the
  certificate to `bindhole.conf`, before `[auth]`, like
  `allowed_hosts = ["ns1.example.com"]`, and restart `bindholed`.
- With the ports 80 and 443, `bindholed` holds port 80, so an ACME client cannot listen
  there for an HTTP challenge. Use a DNS challenge then, or stop `bindholed` while the client
  renews, for example with certbot's `--pre-hook` and `--post-hook`. BIND goes on answering.
- An expired certificate stays in use, with a warning in the log. For a new self-signed
  one, delete both files and restart `bindholed`.

- Other users of the server must not be able to read the key. `bindholed` warns in its log if
  they can.

With TLS, the session cookie is `Secure`. The `bindhole` command does not use the port, so it
works with any certificate.

Once browsers trust the certificate, and `bindholed` has port 443, `hsts = true` keeps
browsers from ever using plain HTTP for the name again. That holds for half a year, also for
other web sites under the same name and if you turn TLS off, so there is no quick way back.

## Rate limiting

Anyone can send an authoritative server queries with someone else's address, so that its
answers flood that victim. `rate-limit` makes `named` stop when the same answer goes to one
network more often than `responses_per_second` in a second.

```console
$ curl -X PUT -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"options": {"rate-limit": {"responses_per_second": 10}}}' \
    http://localhost:8080/api/config/named
$ bindhole reconfig
```

- Every second answer over the limit goes out truncated instead of not at all, so that a real
  client asks again over TCP, which is never limited.
- With `"log_only": true`, `named` only logs what it would drop, to see the effect first.
- bindhole changes `responses-per-second` and `log-only`, and keeps other settings in the
  statement, like `window` or `exempt-clients`. A statement with other rates, such as
  `nxdomains-per-second`, is read-only.
- `"rate-limit": null` removes the whole statement, with those other settings.

## Statistics

`PUT /api/statistics` with `{"enabled": true}` lets `named` count queries. bindhole adds
`zone-statistics yes` to each of its `zone` statements, also of new zones, and a
`statistics-channels` statement that answers only on the server itself, at
[`statistics_port`](configuration.md). All of that goes into `zone_conf`, not into `named.conf`, and `false`
removes it again, with every `zone-statistics yes` in that file. Other values, like
`full`, stay.

```console
$ curl -X PUT -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -d '{"enabled": true}' http://localhost:8080/api/statistics
$ curl -H "Authorization: Bearer $token" http://localhost:8080/api/statistics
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

## Query log

`PUT /api/querylog` with `{"enabled": true}` sets `querylog yes` in the options of
`named.conf`, so that the log stays on after a restart, and tells the running `named`
with `rndc querylog on`. `false` turns it off. If `rndc` fails, `named.conf` stays as it
was.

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

## Clusters

Several bindhole servers can act as one: each answers for the same zones, and each of them can
change them. Plain BIND servers as secondaries are planned.

They share their zones with records and SOA settings, locks, the defaults for new zones, both
web passwords, and the options `allow-query`, `allow-recursion`, `allow-transfer`,
`rate-limit`, `recursion` and `version`. Each server keeps its own addresses, TLS
certificate, `listen-on`, `hostname`, `server-id`, API token, statistics, query log and
history. An option that bindhole cannot edit on a server, or with an entry that it could not
add on others, such as `key`, stays as that server has it.

Update all servers of a cluster together. A server refuses what a newer bindhole sends if it
could take it wrong, and says so.

### Setting up

The servers need bindhole with [TLS](#tls), clocks set by NTP, and to reach each other's web UI
port. On a server of the cluster, or on the first one:

```bash
sudo bindhole cluster invite
```

It prints a join string, which lets one server join within an hour. The web UI makes one too,
under Settings, Servers. On the new server:

```bash
sudo bindhole cluster join
```

Paste the string. The command first shows what joining changes, and asks:

- Zones that the cluster has too get the cluster's records. The ones that were here stay in
  the zone's history, and are listed with the conflicts.
- Zones that only the new server has are added to the cluster.
- The options of BIND and the web passwords become those of the cluster.

Apply the changes of the new server before. The new server reaches the inviting one at the
address in the join string, and the others reach the new one at the address that it connects
from. Where that does not work, give the address with `--url https://ns2.example.com:8443`.

### How changes travel

A change is shared when it is applied, with "Apply changes" or `bindhole reload`, so that
half-done edits stay where they are. Locks, defaults and passwords are shared at once. The
other servers apply what arrives by themselves, but a zone with changes that are not applied
there waits for them, and the web UI says so. All servers give a zone the same serial. Where
very many records of a large zone change at once, the other servers move their lines to the
end of the zone file, without the comments beside them.

A zone too large for one message, with tens of thousands of records, goes in pieces, and the
other server takes it once it has all of them. A server on 1.4.0 or older cannot take such a
zone, and says that the servers run different versions. Until it is updated, other changes may
not reach it either.

A zone is deleted on the other servers only if you delete it with bindhole. A zone file that is
gone for another reason, such as a disk that is not mounted, deletes nothing: the others keep
the zone, and the Servers page says so. So delete a zone with bindhole, not by hand.

### Conflicts

Where two servers change the same records without knowing of each other, the later change
wins. The other one is listed under Settings, Servers, with "Use this one instead" and
"Dismiss". Dismissing it drops its value on all servers. In the same way:

- A lock holds against changes by servers that did not know of it yet.
- Deleting a zone holds against changes that the deleting server had not seen.
- A `CNAME` and other records of one name: the later one stays.
- If `named-checkzone` on a server refuses a merged zone, such as with another version of
  BIND, the latest of the changes are undone on all servers, and listed.

### Removing and leaving

`sudo bindhole cluster remove ns3` takes a server out, or "Remove" on the Servers page, and
`sudo bindhole cluster leave` takes this one out. A removed server does not come back with its
old keys: it has to join again. It keeps its zones and password hashes, so change the
passwords after removing one that you no longer trust. `uninstall.sh --purge` leaves the
cluster before it deletes the zones, so the other servers keep them.

`bindhole cluster status` shows the servers, when each was last reached, and what waits or
does not work.

### Limits

- Zones with records that bindhole cannot write, or with `$INCLUDE` or `$GENERATE`, are not
  shared, and the Servers page says why.
- Comments in zone files stay on their server.
- Every server of a cluster is trusted with everything that the cluster shares.
