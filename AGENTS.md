# AGENT.md

Guidance for AI agents working in this repository. For end-user/maintainer docs, see [README.md](README.md).
For how the system fits together and where to extend it, see [ARCHITECTURE.md](ARCHITECTURE.md).

## What this is

`diagrid-dev-dashboard` is a **single Go binary** that embeds a React + Vite SPA (via `go:embed`) and
acts as a passive, read-only observer for local Dapr development. There is **no Node.js at
runtime** — the frontend is compiled to `web/dist` and baked into the binary at build time.

- **Module:** `github.com/diagridio/dev-dashboard`
- **Toolchain:** Go ≥ 1.26 (`go.mod` pins 1.26.11), Node.js 20 + `npm` (build/test only).
- **Entry point:** `main.go` → `cmd/` (cobra root serves the dashboard; `update` is the only subcommand).

## Repository layout

```
main.go            thin entry point
cmd/               cobra root (serves) + `update` subcommand; no domain logic.
                   Also hosts the connection registry / store-election layer (registry.go,
                   reconciler.go, derive.go, connpool.go): the connections.yaml-backed store
                   list, lazy per-store connection pool, and secretKeyRef resolution.
pkg/               domain packages — each is isolated, none import cmd/
  discovery/       standalone.List() + /v1.0/metadata + /v1.0/healthz enrichment
  workflow/        list / stats / history / terminate / purge (reads the state store)
  statestore/      redis / postgres / sqlite / mongodb client + Detect + secret resolution
  state/           State page: browse / add / delete state-store records
  binarystore/     read-only binary store file reads through the sidecar gRPC API (workflow data references)
  lifecycle/       start / stop / restart of discovered apps and sidecars
  controlplane/    docker/podman detection, inspect, lifecycle actions, log stream
  metadata/        embedded component-metadata catalog (drives the add/edit connection forms)
  resources/       Component / Configuration / Resiliency / HTTPEndpoint YAML loader
  secrets/         local secret-store detection + secretKeyRef/envRef resolution, using
                   the dashboard's own environment/cwd, not daprd's
  logs/            file tail → SSE
  server/          chi router + go:embed SPA mount (one file per domain)
  news/ updatecheck/ logging/ selfupdate/ version/
internal/golden/   golden-file test helpers
web/               React + TypeScript + Vite SPA → web/dist (embedded via web/embed.go)
                   see web/STYLEGUIDE.md for UI styling conventions
scripts/           install.sh, install.ps1, release.sh
test/              test fixtures
```

**Architectural rule:** all logic lives in `pkg/*` domain packages; nothing in `pkg/*` may
depend on `cmd/`. The server mounts as a `chi` sub-router and the SPA is an `fs.FS`, so the
whole thing can later be folded into a `diagrid dashboard` subcommand. Preserve this.

## Build

The SPA must be built **before** the Go binary (the binary embeds `web/dist`). `make build`
does both in order.

```sh
make build                    # builds web/dist, then bin/diagrid-dev-dashboard
make web                      # build the SPA only (cd web && npm install && npm run build)
./bin/diagrid-dev-dashboard   # run it (serves http://localhost:9090, opens browser)
./bin/diagrid-dev-dashboard --no-open --verbose   # no browser, diagnostic logs to stderr
```

Manual equivalent (no `make`):

```sh
cd web && npm install && npm run build && cd ..
go build -o bin/diagrid-dev-dashboard .
```

Sub-path mount: `DASH_BASE_PATH=/dashboard/ make build` then run with `--base-path /dashboard`
(the env var, used at Vite build time, must equal the flag and both must end with `/`).

## Test

Go tests are **build-tag-gated** — a plain `go test ./...` reports "no test files". You MUST
pass `-tags`.

```sh
make test                # unit (Go, -race) + web — the default gate. Does NOT run integration.
make test-go             # = go test -tags unit -race ./...   (uses gotestsum if installed)
make test-web            # = cd web && npm install && npm test   (vitest run)
make test-integration    # = go test -tags integration -race ./...   (CI runs this; make test does not)
make test-e2e            # = go test -tags e2e ./...   (needs local Dapr; skips if absent)
```

Single package / direct invocation:

```sh
go test -tags unit ./cmd/...
go test -tags integration ./pkg/workflow
cd web && npx vitest run src/path/to/file.test.tsx
```

- **unit** (`//go:build unit`) and **web** (Vitest) — self-contained, the everyday gate.
- **integration** (`//go:build integration`) — exercises state-store/workflow read paths and the
  assembled HTTP server. The store contract and workflow parity tests run against temp SQLite
  plus real Redis / PostgreSQL / MongoDB containers (testcontainers-go); the container backends
  skip when no container runtime is available, so a skip there is not a pass. Runs in CI but
  not in `make test`.
- **e2e** (`//go:build e2e`) — drives a real `daprd`; skips when Dapr isn't installed. Runs in CI
  only via the manual `e2e` workflow, once against the latest Dapr 1.18.x and once against the
  latest 1.19.x (resolved by `scripts/latest-dapr-versions.sh`). The fixtures default to 1.18.1;
  set `DAPR_RUNTIME_VERSION` (compose/testcontainers images), `GO_SDK_VERSION` (wfapp's
  go-sdk, e.g. `v1.16.0` for 1.19) and `DAPR_DOTNET_SDK_VERSION` (Aspire `Dapr.Workflow`) to
  run another version locally. For Aspire, the runtime comes from your `dapr init`. With
  `DAPR_RUNTIME_VERSION` ≥ 1.19 the compose test also runs the workflow data-reference
  scenario (`datarefapp` + a `binarystore.in-memory` component, compose profile `dataref`);
  below 1.19 that subtest skips. `TestComposeContainerPosture` runs the same fixture with
  the dashboard **image** (built from the repo `Dockerfile`) as a compose service via the
  `dashboard.yaml` override, covering compose container posture over the compose network
  (sidecar-gRPC workflows without a store, a mounted store, and a stopped sidecar); the e2e
  workflow's compose job runs both compose tests. The compose tests also enable the `actors`
  compose profile (an actor app whose actor pages they check), plus `dataref` on 1.19+.
  `TestAspireDiscovery` runs the Aspire AppHost once per variant, passing it as
  `E2E_ASPIRE_VARIANT`: `contract-executable` (the AppHost's default, sent as an empty value),
  `integration-container`, `integration-executable` and `plain-executable-pinned-port`. The
  `integration-container` variant runs a dashboard image the test builds from this branch's
  `Dockerfile` (the published image predates the contract) and removes afterwards. With
  Homebrew .NET, set `DOTNET_ROOT=/opt/homebrew/opt/dotnet/libexec` or the AppHost can't find
  the runtime.
- **Golden files** (`testdata/golden/*`): regenerate after an intentional shape change with
  `-update`, e.g. `go test -tags integration ./pkg/workflow -run Golden -update`.

```sh
make tidy                # go mod tidy
```

## Release

> Maintainers only. Releasing is a tagged-commit + GitHub Actions (GoReleaser) flow.

Because `go install` can't run `npm`, the tagged commit must embed a prebuilt `web/dist`.
`scripts/release.sh` builds the SPA, makes a **detached** commit force-adding `web/dist` past
`.gitignore`, tags it, and returns you to your branch — so `main` stays free of built assets.

```sh
# From a clean, up-to-date main:
scripts/release.sh vX.Y.Z     # builds SPA, tags a detached commit embedding the UI
git push origin vX.Y.Z        # triggers .github/workflows/release.yaml → GoReleaser
```

Validate locally before tagging (needs GoReleaser v2):

```sh
make release-check            # = goreleaser check  (validate .goreleaser.yaml)
make release-snapshot         # = goreleaser release --snapshot --clean --skip=publish
```

Release matrix is **5 archives**: macOS + Linux (amd64 + arm64) and Windows (amd64). No native
Windows/arm64 — it runs the amd64 build via emulation. Version string is injected from the tag
via ldflags (`diagrid-dev-dashboard --version`).

## Conventions for agents

- **Always run the matching gate before claiming done:** `make test` for Go-unit/web changes,
  `make test-integration` if you touched state-store/workflow/server wiring. Don't assert a fix
  works without showing the test output.
- **Build tags are mandatory** — bare `go test ./...` silently passes by running nothing.
- **Don't commit `web/dist`** to `main`; it's gitignored and only embedded on release tags.
- **Keep `pkg/*` free of `cmd/` imports.** New domain logic goes in a `pkg/<domain>` package
  with its `service.go` + response types; HTTP wiring goes in `pkg/server` (one file per domain).
- **Follow the UI style guide for frontend work.** New pages/components compose the existing
  class vocabulary and design tokens in `web/src/styles/theme.css` — don't hardcode colors or
  reinvent primitives. See [`web/STYLEGUIDE.md`](web/STYLEGUIDE.md).
- **Mostly read-only product surface:** the dashboard observes; it never edits component YAML or
  app code. The mutating operations are limited to:
  - workflow terminate/purge (and the explicit force-delete fallback);
  - managing the user's own saved state-store connections (the `connections.yaml` registry under
    `~/.dapr/dev-dashboard/`, written `0600`);
  - State page record writes and deletes, only when the user asks for them;
  - app lifecycle actions on discovered apps (stop for all; start/restart for compose apps;
    refused for Testcontainers apps) and clearing stopped apps from the list (non-destructive);
  - control-plane lifecycle actions (start/restart/stop of the known `dapr_*` control-plane
    containers via the resolved container runtime, allowlisted to those container names);
  - publishing a test message to a subscription's pub/sub topic from the Subscriptions page.

  Don't add other side-effecting behavior without an explicit ask.
- Commit/push only when asked; the project uses Conventional Commit prefixes (`feat:`, `refactor:`,
  `docs:`) — match the existing `git log` style.

For how the system fits together and where each extension point lives, see
[ARCHITECTURE.md](ARCHITECTURE.md). For the original design rationale, see
[`docs/specs/2026-06-25-dev-dashboard-design.md`](docs/specs/2026-06-25-dev-dashboard-design.md).
