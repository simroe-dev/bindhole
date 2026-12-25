# AGENTS.md

## Project overview

bindhole manages an **authoritative BIND server** through a web interface. It is
a single monorepo. BIND itself is the engine; bindhole is the management layer —
it safely edits zone files and `named.conf`, validates and applies changes via
`rndc`, and serves a REST API + embedded web UI.

## Repository layout

- `Makefile` — the container entry point; every target runs in an OCI image via `$(CONTAINER)` (default podman)
- `Dockerfile` — multi-stage build of the binary (web → engine with embedded dist)
- `engine/cmd/bindholed/` — daemon entry point: the web process, with `--worker` the worker, with `--helper` the helper and with `--sync` the sync process; one-time jobs for the installer (`--get`, `--add-include`, `--remove-include`), and `--ask` and `--api` for the `bindhole` command
- `engine/internal/worker/` — what the web process gets from the worker: the TLS certificate; `engine/internal/api/forward.go` passes the requests on
- `engine/internal/helper/` — the orders that the helper takes from the worker, and the open ports that it gives to the web process
- `engine/internal/socket/` — the unix sockets between them, and who may connect
- `engine/internal/safefile/` — writes files whole, with the right access
- `engine/internal/cluster/` — what the servers of a cluster share, and how their writes merge; no I/O
- `engine/internal/share/` — this server's part in a cluster: publishes what it changes once named uses it, writes what others change into the files, and joins and syncs
- `engine/internal/seal/` — the keys, sealed messages and join strings of a cluster
- `engine/internal/courier/` — sends the worker's messages to other servers, from the sync process
- `engine/internal/config/` — TOML config loading + validation
- `engine/internal/api/` — REST handlers, one file per area; `gate.go` decides who may do what
- `engine/internal/auth/` — argon2id password hash, sessions + CSRF, bearer API token
- `engine/internal/bind/` — the core: the tokenizer/editor of zone files, their validation gate, history, record locks and change guardrails
- `engine/internal/namedconf/` — the parser/editor of `named.conf` and its parts
- `engine/internal/program/` — runs the programs of BIND (`named-check*`, `rndc`, `dig`, `systemctl`) as BIND's user
- `engine/internal/statschannel/`, `engine/internal/querylog/` — query counts from BIND's statistics channel, and the query log from the journal
- `engine/internal/statedir/` — the locks, the backups and what named has still to do, in `state_dir`
- `engine/internal/refusal/` — why a request is refused, with a key for the UI
- `engine/internal/golden/` — files that tests write, and check for the web UI
- `engine/internal/webui/` — `go:embed` of the built UI
- `web/src/` — Vue 3 app: typed API client, Pinia stores, router, views, components
- `web/tests/` — vitest; `helpers.ts` runs the whole UI against a fake `bindholed`
- `installer/` — online-install.sh (downloads a release: one-line install and `bindhole update`), install.sh (installs it)/uninstall.sh, `bindhole` CLI, `advanced/Scripts/`, `advanced/Templates/`, bash completion, manpage
- `release/` — `package.sh`, which makes the files of a release for `make dist`
- `test/` — `run.sh` (BATS in distro containers), `installer/` (the tests and the image that they run in), `e2e/` (a server and a client, each in a container), `upgrade/` (from the last release), `vm/` (a machine with SELinux)
- `.github/workflows/` — `ci.yml` runs the targets of the `Makefile`; `release.yml` publishes a release of a `v*` tag, after `ci.yml` and `make test-release`
- `docs/` — the REST API, features in detail, settings and development; keep it in step with the code
- `.devcontainer/` — dev container: Go + Node 26 + shellcheck + BATS + bind9utils
- `dev/` — config for `make dev-engine`; its password is public

## Dev environment tips

- **Container-first**: the host needs only podman (or docker) + git + make. Do not install Go, Node, shellcheck or BATS on the host; do not add Makefile targets that assume host toolchains.
- `make help` lists every target. Verification: `make test-engine`, `make lint-engine`, `make test-web`, `make lint-shell`, `make test-installer`, `make e2e`; full build: `make build`.
- podman cannot run inside Claude Code's sandboxed Bash environment (`/run` is a read-only tmpfs there, and podman needs `/run/user/<uid>/libpod`); container commands run outside the sandbox via the permission prompt.
- Cache volumes (`bindhole-gocache`, `bindhole-gomod`, `bindhole-nodemodules`) keep repeat container runs fast; `make distclean` removes them.
- Installed scripts must remain executable; keep them bash-compatible across all supported distros (Debian 13+/Ubuntu 26.04+, openSUSE Leap 16+ and Tumbleweed, Fedora).

## Testing instructions

- Engine: `make test-engine` (gofmt check + go vet + go test) and `make lint-engine` (staticcheck). Zone-editor and named.conf tests use fixture files in `engine/internal/bind/testdata/`, which the other packages share, and a **fake `named-checkzone`** and **`named-checkconf`** wired through the configurable validator paths — no BIND installation needed for unit tests.
- Web: `make test-web` (eslint + prettier + vue-tsc + vitest). Tests of pages find buttons and fields by the text that a user sees, and check what was sent to the API.
- A change of what the API answers, of pending changes or of record types: `make web-answers` writes `web/tests/api-answers.ts` and `record-types.ts`, then change `web/src` and `web/tests/helpers.ts` until `make test-web` passes. A new route that the UI calls goes into `answers_test.go`.
- Installer: `make lint-shell` (shellcheck is enforced, CI runs it) and `make test-installer` (BATS in a Debian container with systemd). These tests install, upgrade and remove BIND and bindhole for real; only what cannot be real there has stand-ins. `make test-installer TEST_IMAGE=fedora:latest` runs them on another distribution: do that for each one that a change concerns.
- End-to-end: `make e2e` — installs the binary of `make build` like on a server, in a container with systemd, and uses it over a podman network from another container. There, `test/e2e/client.bats` changes zones and options like the web UI does, and asks the real BIND with `dig` whether it serves the result. It also takes a `TEST_IMAGE`. Then `web/tests/real/` runs the UI itself against that server: `web/tests/helpers.ts` only says what the API should answer. `make test-release` runs all of it with the files of `make dist`, installed as users do, and `release.yml` does so before it publishes them.
- Upgrades: `make test-upgrade` goes from the last release (`UPGRADE_FROM`) to this source, back and forward again. Run it after changes to units, users, settings or the installer.
- Machine: `make test-vm` runs the command tests with SELinux enforcing. Containers do not apply all limits of systemd, such as `RestrictNetworkInterfaces`, so run it after changes to the units.
- Units: some directives switch off others without a word (`ProtectProc` opens `/run` again). "The worker cannot become root of the whole system" in `command.bats` looks from inside, so add there what a change could open.
- Run the relevant target(s) before proposing changes; CI runs the full set.
- Add or update tests for any behavioural change.

## PR instructions

- v1 scope is zones + records CRUD, history and restore of zones, record locks, change guardrails, defaults for new zones, clusters of servers that share them, zone file import and export, named.conf options editing, rndc control, record tests, query statistics, the query log, and installing and updating from GitHub releases.
- Stability comes before features: prefer conservative, well-tested changes; every write path is validate-before-commit.
- Never pass user-supplied strings through a shell. All external calls (`rndc`, `named-checkzone`, `named-checkconf`, `dig`, `systemctl`) go through `exec.Command` argument arrays.
- Match the existing style of surrounding code: Go via gofmt, bash shellcheck-clean with quoted variables, web via prettier/eslint.
- Use Unix line endings (LF). Code is licensed under the GNU AGPL, version 3 or later (`AGPL-3.0-or-later`).
- The correct project spelling is "bindhole" (all lowercase, no hyphen).

## Security considerations

- `bindholed` is four processes: the web process, the worker, the helper and the sync process. Use these names. The web process runs as `bindhole-web`, and passes everything under `/api/` on, without looking at it. The worker (`--worker`) checks every login, session and token, and edits BIND's files; quote and validate everything, and treat all API input as untrusted. What it does for requests without a login has to stay as little as possible.
- The worker is root, but its unit must keep it from becoming root of the system: it writes only to the directories in `ReadWritePaths`, and reaches neither systemd nor D-Bus. Nothing that root runs or trusts may be in those directories. It sees only what it needs of `/var`, `/srv`, `/opt` and, on Debian and Ubuntu, `/etc` (`cmd/bindholed/view.go`): a new need goes there, with a test. Its unit leaves `/run` empty but for what it binds in, as a read-only mount keeps nobody from connecting to a socket: a new need is bound in there, with a test in "The worker cannot become root". The worker keeps its signals to itself and off the abstract sockets of others with Landlock (`confine.go`). What needs more is an order to the helper (`--helper`), which writes only in `/etc` and has to stay small, check each order by itself, and never take a path, unit or program from the worker.
- The worker runs the programs of BIND as BIND's user (`bind.Account`). A new external program has to do so, too.
- The worker has no network. The sync process (`bindholed --sync`, user `bindhole-sync`, no capabilities) sends its messages to the other servers of a cluster: give it no secrets, as messages are sealed (`seal`). `/api/cluster/join` and `/api/cluster/sync` need no login, so they must not read a message before its `Bindhole-Ticket` fits, do nothing before the sealed message opens, and stay limited in size and rate. A server of the cluster is trusted with everything, and one that is removed must never come back.
- The web process is what attackers reach first, so the worker must not trust it with more than it needs. Without a login, it gets only the TLS certificate with its key from the worker, and its open ports from the helper: add no secret there. The worker believes only what that process alone sees: the addresses of a connection, and whether it has TLS (`api.Forward`). So it answers only on `/run/bindhole/worker.sock` (`root:bindhole-web`, 0660, and the user is checked).
- Zone and `named.conf` writes are gated: temp file → `named-check*` → atomic rename, with timestamped backups in `/var/lib/bindhole/backups/`. Never write a zone file in place, and never skip the validation gate.
- `named` is not trusted with root's files: on Fedora and openSUSE it can create files next to the zone directory. Set owner, mode and attributes of a new file through the open file (`safefile.Access`), never by its path, and refuse a zone directory that others than root can change (`checkDir`).
- At start, `bindholed` closes zone transfers and BIND's CHAOS answers where `named.conf`
  does not set them (`bind.insecure_defaults`). Never change a value that is set.
- Without `allow-recursion`, BIND takes the list of `allow-query`: `any` there makes an open
  resolver. So every change of the options goes through `changeOptions`, which limits it.
- Secrets live in `/etc/bindhole/` (config with the argon2id password hash + bearer API token, mode 0600, root-owned). A new installation has the web UI on `0.0.0.0:8443` with TLS, and an upgrade keeps what there is — keep the README's firewall/localhost-bind warning accurate.
- The TLS certificate and key are in `/etc/bindhole/tls/`, where ACME clients may own them:
  the helper creates a pair only if neither file exists and never writes over one. With
  `tls = true` it never falls back to plain HTTP.
- `installer/online-install.sh` is piped into `bash` and installs as root, with `sudo` for a user who is not root: its code stays in functions that only the last lines run, so that a cut-off download does nothing, and only a version that looks like one goes into a URL. `BINDHOLE_RELEASES` is for the tests.
- All users of a system can see the arguments of its processes. In the scripts, passwords and join strings of clusters go through pipes only, and the API token not at all: `bindholed --api` reads it.
- Members of the group `bindhole` run `bindhole status` and `zones list` without `sudo`, through `/run/bindhole/bindhole.sock` (`root:bindhole`, 0660). It answers only `GET /api/info` and `GET /api/zones`, without a login (`api.NewReader`): add nothing there that changes something, or that these users must not see. The command asks with `bindholed --ask`, not `curl`, as AppArmor profiles can keep `curl` from the socket.
- Login is rate-limited and only answers known host names (against DNS rebinding); browser sessions use a cookie + `X-CSRF-Token` header, and those of a viewer reach only routes with the access `viewer`, which must change nothing; automation uses the bearer token, which only works from the server itself unless `auth.remote_token` is set.
- Zone files containing `$GENERATE`/`$INCLUDE` or other unsupported syntax must be rejected for editing with a clear error, never guessed at.
- The engine sends a strict `Content-Security-Policy`: the UI cannot use inline scripts or styles, `data:` URLs, or anything from another server. Never use `v-html`, as names and texts in zone files are untrusted.
- `web/.npmrc` keeps npm from running scripts of packages and from installing versions that are younger than a week. Leave it that way, and be slow to add dependencies: what is in the UI can do everything that the admin can.
- If you believe you have found a vulnerability, report it privately (GitHub security advisory process), not via a public issue.

## Common pitfalls

- Renaming `installer/install.sh` or the files of a release (`VERSION`, `SHA256SUMS`, the tarball): the `bindhole update` of servers with an older release looks for exactly these.
- Editing zone files without preserving comments/layout — the tokenizer/editor must stay conservative; reject unsupported directives rather than risk corruption.
- Forgetting the SOA serial bump: every record change must bump the serial (timestamp or increment, per config).
- Changing how backups are named (`<name>-<UTC time>`): the history of zones reads them, and `uninstall.sh --purge` finds them by that pattern.
- Assuming the host has a toolchain — everything builds and verifies in containers.
- Changing installer behaviour without updating the BATS tests in `test/`.
- Reading `bindhole.conf` or editing `named.conf` with bash. The scripts let `bindholed` do both, so that there is one parser and one validation gate.
- Adding a setting without adding it to `installer/manpages/bindhole.8` (a test of the engine compares them).
- Using a colour of Tailwind like `bg-black`: `web/src/style.css` defines all colours that exist, and a class for another one does nothing, without any error.
- Publishing privileged host ports — rootless podman constraints mean e2e/dev stay on high ports (8080/8443/5173) or inside podman networks.
