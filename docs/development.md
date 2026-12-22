# Development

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

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) is a workflow for GitHub Actions
that runs all of these tests, on every system that the installer supports.
[AGENTS.md](../AGENTS.md) describes the layout of the code and the rules for changes.

With `make dev` running, open http://localhost:5173 and log in with the password
`bindhole`. A change in `web/` is visible at once; one in `engine/` needs a
restart. There is no BIND in the container, so you can edit zones, but not apply the
changes. The servers are reachable from this machine only, unless you use
`make DEV_BIND=0.0.0.0 dev`. From another machine, open the IP address of this one,
as Vite refuses other host names than `localhost`.
