# Configuration

`bindholed` reads `/etc/bindhole/bindhole.conf` when it starts. After a change:
`systemctl restart bindholed`. The file must exist, but every key is optional. These
are the defaults:

```toml
listen = "0.0.0.0:8080"             # web UI and REST API; "[::]:8080" adds IPv6
tls = false                         # true: TLS on tls_port, and listen redirects to it;
                                    # the installer sets it for a new installation
tls_port = 8443                     # on the address of listen
hsts = false                        # true: browsers must use TLS for this name from now on
trusted_proxies = []                # reverse proxies that say who the client is
allowed_hosts = []                  # more names under which browsers may log in
state_dir = "/var/lib/bindhole"     # has the backups of changed files, and the locks
keep_versions = 0                   # backups of each file that stay; 0: all; the installer
                                    # writes 100 into a new file

[auth]
password_hash = ""                  # argon2id; while empty, web login is off
viewer_password_hash = ""           # for logins that change nothing
token_file = "/etc/bindhole/token"  # API token of root, created on the first start
remote_token = false                # true: the token works from other computers too
session_timeout = "30m"             # for a browser session that is not used

[bind]
rndc = "/usr/sbin/rndc"
rndc_key = ""                       # key file for rndc -k; empty: rndc decides
checkzone = "/usr/bin/named-checkzone"
checkconf = "/usr/bin/named-checkconf"
dig = "/usr/bin/dig"                 # for testing records
service = "named"                   # the systemd unit for a restart
user = ""                           # that BIND runs as; empty: named or bind
named_conf = "/etc/bind/named.conf"
zone_conf = "/etc/bind/named.conf.bindhole"  # gets a statement for each new zone
zone_dir = "/etc/bind/zones"        # has a file example.com.zone for example.com
serial = "date"                     # like 2026121500; or "increment": 1, 2, 3, ...
statistics_port = 58053             # where named serves statistics, on 127.0.0.1
insecure_defaults = false           # true: BIND's defaults for transfers, version, host name and recursion
```

See [TLS](features.md#tls) for `tls`, and [Closed by
default](features.md#closed-by-default) for `insecure_defaults`.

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

The installer makes `zone_dir`. It has to belong to root, and only root may write in it, or
bindhole reads and changes no zones there: it does both as root, so nobody else may be able
to swap a file under its hands. A zone file that is a link has to lead only through such
directories.

After a change of `zone_dir`, `state_dir`, or the directory of `named_conf` or `zone_conf`,
run the installer again: `bindholed-worker` can only write to the directories that the
installer has put into its unit. It refuses a directory that root runs or trusts, such as
`/usr` or `/var/lib`, and in `/etc` takes only those of BIND, `/etc/bind` and `/etc/named`.

Of `/var`, `/boot`, `/srv`, `/opt`, `/mnt`, `/media` and the `/.snapshots` of openSUSE,
`bindholed-worker` sees only what BIND and bindhole need, and on Debian and Ubuntu the same
goes for `/etc`. On Fedora and
openSUSE `named.conf` is right in `/etc`, so `/etc` stays visible there, `/etc/shadow`
included, but for folders with keys of other services. The installer reads `named.conf` and
`bindhole.conf` to find what to show. So run it again after you name a file in another place
there, or add its folder with `BindReadOnlyPaths=` in `systemctl edit bindholed-worker`.

`bindholed` runs the programs in this file, so it does not start if others than root can
change it.

## Reverse proxies

A reverse proxy hides who sends a request. Name it, and `bindholed` takes the address of the
client from the header `X-Forwarded-For` instead, for its log and to count wrong passwords:

```toml
trusted_proxies = ["127.0.0.1"]
```

It ignores that header from everyone else. If the proxy sends `X-Forwarded-Proto: https`, the
session cookie is `Secure`. Requests with one of the usual headers of proxies never count as
from the server itself, so the API token needs `remote_token` behind a proxy.

## Services

bindhole runs as four services, so that each has only the rights that it needs:

| Service            | User           | What it does                                                |
|--------------------|----------------|-------------------------------------------------------------|
| `bindholed`        | `bindhole-web` | serves the web UI, and passes requests to the API on        |
| `bindholed-worker` | `root`, but sees only what it needs, and writes only to the directories of BIND and the backups | checks logins and changes BIND |
| `bindholed-helper` | `root`         | takes a few orders from the worker                          |
| `bindholed-sync`   | `bindhole-sync` | sends the worker's messages to the other servers of a cluster |

Each service has a limit on its memory and tasks, so that a fault cannot starve BIND. The
worker may use half of the server's memory, as large zones need much of it, and each other
service 512 MB. To change a limit, use `systemctl edit`.

The helper opens the ports for `bindholed`, saves the hash of a new password, restarts BIND,
and replaces the files of BIND that are right in `/etc`, as on Fedora and openSUSE. When it
starts, it creates the API token and the certificate if they are missing. It can write in
`/etc`, and in the directory of a token that is elsewhere. The worker runs
`named-checkzone`, `named-checkconf`, `rndc`, `dig` and `journalctl` as the user of BIND. It
has no network, so `bindholed-sync` sends its messages, which it seals so that the sync
service cannot read or change them.

They reach each other through sockets in `/run/bindhole`. `systemctl restart bindholed`
restarts all four. To change how one of them runs, use `systemctl edit` with its name.

If bindhole runs in a container, the container needs the capability `SYS_ADMIN`. Without it,
systemd cannot sandbox the services, and `bindholed` does not start. In a container that runs
as root, `SYS_ADMIN` lets it come close to root on the host, so prefer one without root, as
rootless podman makes them.
