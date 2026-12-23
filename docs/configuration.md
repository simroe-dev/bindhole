# Configuration

`bindholed` reads `/etc/bindhole/bindhole.conf` when it starts. After a change:
`systemctl restart bindholed`. The file must exist, but every key is optional. These
are the defaults:

```toml
listen = "0.0.0.0:8080"             # web UI and REST API; "[::]:8080" adds IPv6
tls = false                         # true: TLS on tls_port, and listen redirects to it
tls_port = 8443                     # on the address of listen
state_dir = "/var/lib/bindhole"     # has the backups of changed files, and the locks
keep_versions = 0                   # backups of each file that stay; 0: all

[auth]
password_hash = ""                  # argon2id; while empty, web login is off
token_file = "/etc/bindhole/token"  # API token, created on the first start
remote_token = false                # true: the token works from other computers too
session_timeout = "30m"             # for a browser session that is not used

[bind]
rndc = "/usr/sbin/rndc"
rndc_key = ""                       # key file for rndc -k; empty: rndc decides
checkzone = "/usr/bin/named-checkzone"
checkconf = "/usr/bin/named-checkconf"
dig = "/usr/bin/dig"                 # for testing records
service = "named"                   # the systemd unit for a restart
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
bindhole changes no zones there: it writes them as root, so nobody else may be able to swap
a file under its hands.

## Services

bindhole runs as two services. `bindholed` serves the web UI as the user `bindhole-web`, and
passes on what the UI and the API ask for. `bindholed-worker` checks the logins and changes
BIND, as root. Only `bindholed` reaches it, through `/run/bindhole/worker.sock`. `systemctl
restart bindholed` restarts both. To change how one of them runs, use `systemctl edit` with
its name.

If bindhole runs in a container, the container needs the capability `SYS_ADMIN`. Without it,
systemd cannot sandbox a service that runs as a user of its own, and `bindholed` does not
start.
