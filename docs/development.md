# Development

The host needs nothing but **podman** (or docker), git, and make. Go, Node,
shellcheck and BATS all run in containers via the Makefile:

```console
$ make help             # list every target
$ make build            # web/dist embedded into bin/bindholed
$ make dist             # build, then the files of a release into bin/release
$ make test-engine      # gofmt + go vet + go test in a golang container
$ make lint-engine      # staticcheck over the engine, which it downloads first
$ make test-web         # eslint + prettier + vue-tsc + vitest in a node container
$ make web-answers      # writes the API's answers for the type check of the web UI
$ make lint-shell       # shellcheck over the installer and its tests
$ make test-installer   # installs, upgrades and removes bindhole in a container
$ make e2e              # installs it in a container, and uses it from another one
$ make test-release     # the same with the files of make dist, installed as users do
$ make test-upgrade     # upgrades the last release there, and goes back
$ make test-vm          # installs it in a virtual machine with SELinux enforcing
$ make test-race        # go test with the race detector
$ make fuzz             # random input for the parsers, for FUZZ_TIME=30s each
$ make check-vulnerabilities  # known flaws in the dependencies, from the network
$ make dev-engine       # engine alone on http://localhost:8080, password: bindhole
$ make dev              # engine :8080 + Vite dev server :5173 for the browser
```

Override the runtime with `make CONTAINER=docker <target>`. That works for all targets but
`make test-installer`, `make test-upgrade`, `make test-vm` and `make e2e`, which need podman,
as they start a container with systemd, or a machine. The first two and `make e2e` use Debian 13, unless you name another system, like
`make e2e TEST_IMAGE=fedora:latest`. Cache volumes (`bindhole-gocache`, `bindhole-gomod`,
`bindhole-nodemodules`) keep repeat runs fast; `make distclean` removes them.

`web/tests/api-answers.ts` has answers of the API with the types that the UI expects of
them, and `web/tests/record-types.ts` the engine's record types. A test of the engine fails
when they are out of date: run `make web-answers`, and change `web/src` until `make test-web`
passes.

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) is a workflow for GitHub Actions
that runs all of these tests, on the newest release of each system that the installer
supports. Before [`release.yml`](../.github/workflows/release.yml) publishes a release, it
installs and tests the very files that it publishes, with `make test-release`. [AGENTS.md](../AGENTS.md) describes the layout of the code and the rules for changes.

With `make dev` running, open http://localhost:5173 and log in with the password
`bindhole`. A change in `web/` is visible at once; one in `engine/` needs a
restart. There is no BIND in the container, so you can edit zones, but not apply the
changes. The servers are reachable from this machine only, unless you use
`make DEV_BIND=0.0.0.0 dev`. From another machine, open the IP address of this one,
as Vite refuses other host names than `localhost`.

## Building from source

To install your own build, make it on a machine with podman and copy it to the server. Both
machines need the same kind of processor, and only x86-64 has been tested so far.

```console
$ make build
$ tar -czf bindhole.tar.gz --transform 's,^,bindhole/,' bin/bindholed installer LICENSE
$ scp bindhole.tar.gz ns1.example.com:
```

On the server:

```console
$ tar -xzf bindhole.tar.gz
$ sudo bash bindhole/installer/install.sh
```

## Releasing

A tag makes the release. [`release.yml`](../.github/workflows/release.yml) runs all tests,
builds with `make dist` and publishes the files that
[`installer/online-install.sh`](../installer/online-install.sh) downloads. Do not create the
release by hand.

1. Set `UPGRADE_FROM` in the `Makefile` to the last release, and run `make test-upgrade`.
2. Set the new version in `README.md`, `SECURITY.md`, `web/package.json` and
   `web/package-lock.json`, and commit.
3. Tag and push:

   ```console
   $ git tag v1.2.0
   $ git push origin main v1.2.0
   ```

A tag like `v1.2.0-rc1` makes a prerelease, which servers do not update to. To try one, run
its own `online-install.sh`, from `releases/download/v1.2.0-rc1/`, with `--version v1.2.0-rc1`.

The repository has to be public, or servers cannot download from it. With immutable releases
turned on in its settings, nobody can change the files of a published release.
