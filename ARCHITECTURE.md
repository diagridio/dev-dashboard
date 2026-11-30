# Architecture

This document explains how the Diagrid Dev Dashboard is put together: its components,
how they fit, and how the dashboard discovers and reads everything it shows (sidecars,
applications, workflows, control-plane services, resources, logs). It is written for
people **and** agents who want to understand the structure and extend it safely.

For end-user docs (install, run, use cases) see [README.md](README.md); for building,
testing, linting and releasing see [CONTRIBUTING.md](CONTRIBUTING.md).
For the agent working agreement (build/test gates, conventions) see [AGENTS.md](AGENTS.md).
For UI styling conventions see [`web/STYLEGUIDE.md`](web/STYLEGUIDE.md).

---

## 1. Mental model

The dashboard is a **single Go binary** that:

1. **Observes** local Dapr development — it discovers your apps; it only starts or stops
   them when you use the explicit lifecycle controls.
2. **Embeds** a React SPA (via `go:embed`) and serves it from the same origin as its API.
3. **Discovers** running apps from merged sources — the local process table (the same
   scan as `dapr list`), Docker Compose containers, Dapr Testcontainers sessions, and the
   Aspire `DEVDASHBOARD_APP_*` env contract when present — then enriches each with a live
   `GET /v1.0/metadata` call to the sidecar.
4. **Reads workflows** from the Dapr **state store** backend (Redis / PostgreSQL / SQLite / MongoDB)
   when it can open one, and **live from the sidecar's gRPC workflow API** (Dapr ≥ 1.17)
   per app when it can't — Testcontainers apps always, and every reachable sidecar when no
   store is openable. That is what makes `state.in-memory` workflows inspectable.
5. **Degrades gracefully** — a down sidecar, an unreachable store, or a missing runtime
   turns into a partial result or a clear error, never a crash.
6. **Resolves secret references** (`secretKeyRef` / `envRef` in component metadata and
   HTTPEndpoint headers) both for display on the Components and HTTP Endpoints pages and to
   open state-store connections that need them —
   using the **dashboard's own environment and working directory, not daprd's**. The
   dashboard is a separate process: a `secretstores.local.env` reference reads the
   dashboard's environment, not the app's or daprd's, and a relative `secretsFile` for
   `secretstores.local.file` is resolved against a documented candidate list rather than
   daprd's cwd.

The only mutating operations in the entire product are:

- workflow **terminate/purge** (with an explicit force-delete fallback);
- managing your own saved **state-store connections** (persisted to
  `~/.dapr/dev-dashboard/connections.yaml`, mode `0600`);
- **State page** record writes and deletes, only when the user asks for them;
- **app lifecycle** actions (`pkg/lifecycle`): stop for `dapr run` and compose apps;
  start/restart for compose apps only; refused for Testcontainers apps (ryuk owns the
  containers, the test process owns the app) and for Aspire-managed apps. Clearing stopped
  apps from the list is non-destructive (it only hides them);
- **control-plane lifecycle** actions (start/restart/stop of the self-hosted
  `dapr_scheduler` / `dapr_placement` containers, plus compose-run placement/scheduler
  containers found by the last listing, never arbitrary names);
- **publishing a test message** to a subscription's pub/sub topic through the sidecar.

### Top-level data flow

```
                         ┌──────────────────────────────────────────────────────┐
   Browser (SPA) ──HTTP──▶  diagrid-dev-dashboard binary (127.0.0.1:9090)        │
        ▲   ▲             │                                                      │
        │   │  SSE        │  cmd/         cobra root, flags, serve boot          │
        │   └─────────────┤  pkg/server   chi router + go:embed SPA              │
        │                 │  reconciler   apps → stores → active store           │
        │  static assets  │  pkg/discovery process / compose / testcontainers    │
        └─────────────────┤  pkg/workflow list / history / purge                 │
                          │  pkg/state    state record browse / add / delete     │
                          │  pkg/statestore redis / postgres / sqlite / mongodb  │
                          │  pkg/lifecycle app start / stop / restart            │
                          │  pkg/controlplane docker/podman inspect+logs         │
                          │  pkg/resources / logs / news / metadata              │
                          └───────┬───────────────────────┬──────────────────────┘
                    HTTP /v1.0/*  │                        │ files / TCP / exec
                                  ▼                        ▼
                       running daprd sidecars   ~/.dapr, resource paths,
                                                state-store backend, container runtime
```

All SPA data comes from its **own origin**. Cross-origin data (the Diagrid product feed)
is proxied through the backend. The one exception is anonymous usage telemetry: unless
`DEVDASHBOARD_TELEMETRY_OPTOUT=true`, the SPA loads Datadog RUM (`web/src/lib/telemetry.ts`),
which sends events to Datadog directly.

---

## 2. Repository layout

```
main.go                 thin entry point → cmd.Execute()
cmd/                    cobra root + subcommands; process wiring; NO domain logic
  root.go               command tree, global flags, runServe() boot + shutdown
  serve.go              assembleOptions(): builds server.Options + closers
  registry.go           connections.yaml-backed connection registry (ConnRegistry)
  reconciler.go         apps → detected stores → elected active store; implements
                        server.StoreRegistry + server.WorkflowBackend
  derive.go             derivePaths() + appsFingerprint() (reconcile trigger)
  connpool.go           lazy per-store connection pool (identity-keyed)
  mode.go               --mode / DEVDASHBOARD_MODE resolution + container posture
  sources.go            mode → discovery scanners + control-plane families
  listen_error.go       friendly "port in use" error
  newsfeed.go           product-feed source: production URL, or a local override via
                        DEVDASHBOARD_NEWS_FEED_URL (file path, file:// or http(s); 5s TTL)
  update.go             `update` subcommand → pkg/selfupdate
  update_notice.go      startup update notice / offer
  restart_*.go          re-exec after a self-update (unix / windows)
  workflow.go           store-election precedence (newStoreRegistry)
pkg/                    domain packages — each isolated, none import cmd/
  discovery/            standalone.List() + /v1.0/metadata + /v1.0/healthz enrichment;
                        also scans compose containers (scan_compose.go), Testcontainers
                        daprd containers (scan_testcontainers.go, tar_extract.go), and the
                        DEVDASHBOARD_APP_* env contract for aspire and compose container
                        posture (scan_contract.go, contract_liveness.go); Merge + FilterAspire
  statestore/           Store client (redis/postgres/sqlite/mongodb), Detect, secret resolution
  state/                State page: browse / add / delete state-store records
  binarystore/          read-only binary store file reads via the sidecar's gRPC
                        `GetBinaryFileAlpha1` (1 MiB cap); backs workflow data references
  workflow/             list / stats / history / terminate / purge; store-backed reads
                        (service.go) + sidecar-gRPC reads (sidecar.go) routed per app
                        (composite.go)
  controlplane/         docker/podman detection, inspect, lifecycle actions, log stream
  lifecycle/            start / stop / restart of discovered apps and sidecars, plus the
                        overlay that keeps stopped apps listed (and hides cleared ones)
  containerruntime/     docker/podman resolution + exec runner (shared by controlplane & discovery)
  resources/            Component / Configuration / Resiliency / HTTPEndpoint YAML loader
  secrets/              local secret-store detection + secretKeyRef/envRef resolution,
                        delegating to components-contrib's own local.file / local.env
                        stores; feeds pkg/resources and cmd/reconciler
  logs/                 file tail → line channel
  news/                 Diagrid product-feed proxy (cache + singleflight)
  metadata/             embedded component-metadata catalog (drives connection forms)
  server/               chi router + go:embed SPA mount (one file per domain)
  updatecheck/          latest-release check behind the CLI notice and /api/update-check
  selfupdate/ version/ logging/
internal/golden/        golden-file test helpers
web/                    React + TypeScript + Vite SPA → web/dist (embedded via embed.go)
  src/pages/            one component per route (+ component-builder, resiliency-builder)
  src/components/        reusable UI (wizard/, form/ subdirs)
  src/hooks/            TanStack Query data hooks + useLogStream / useFollowScroll
  src/lib/              api, refresh (polling), connection (backend health), query client, helpers
  src/styles/theme.css  design tokens + component classes
  STYLEGUIDE.md         UI conventions, enforced by src/test/styleguide.test.ts
scripts/                install.sh, install.ps1, release.sh
```

**Architectural rule (load-bearing):** all logic lives in `pkg/*` domain packages, and
**nothing in `pkg/*` imports `cmd/`**. The server mounts as a `chi` sub-router and the SPA
is an `fs.FS`, so the whole dashboard can later fold into a `diagrid dashboard` subcommand
without untangling dependencies. Preserve this when extending.

---

## 3. Process lifecycle (`cmd/`)

`main.go` → `cmd.Execute()` builds a cobra root whose own `RunE` serves the dashboard
(`cmd/root.go`); there is no separate `serve` subcommand. `Execute()` installs a signal-cancelled context (Ctrl-C / SIGTERM) that
threads through everything.

### Global flags (`cmd/root.go`)

| Flag | Default | Controls |
|------|---------|----------|
| `--port` | `9090` | HTTP listen port (`8080` default in container posture) |
| `--bind` | `127.0.0.1` | Listen address (`0.0.0.0` default in container posture) |
| `--mode` | unset | Exclusive discovery filter: `dapr-run`, `compose`, `test-containers`, `aspire`; unset = complete scan; `compose` (like `aspire`) selects container posture when the `DEVDASHBOARD_APP_*` contract is present (compose additionally requires running in a container) (env: `DEVDASHBOARD_MODE`, flag wins) |
| `--base-path` | `""` | Sub-path mount, e.g. `/dashboard` (must match the SPA's `DASH_BASE_PATH` build var) |
| `--no-open` | `false` | Skip auto-opening the browser |
| `--statestore` | `""` | Explicit state-store component YAML; disables auto-detection |
| `--namespace` | `default` | Dapr namespace for workflow state keys |
| `--verbose` | `false` | Emit diagnostic slog output to stderr |
| `--no-promotion` | `false` | Hide the promotion banner; `/api/news` omits `promotion` (env: `DEVDASHBOARD_NO_PROMOTION=true`, flag wins) |
| `--resources-collapsed` | `false` | Start with the Resources sidebar collapsed (env: `DEVDASHBOARD_RESOURCES_COLLAPSED=true`, flag wins) |

The only subcommand is `update [version]` (self-update). (`cmd/workflow.go` is not a
subcommand — it holds the store-election and target-resolution helpers used by the
reconciler.)

Environment variables read at startup: `DEVDASHBOARD_MODE` (same as `--mode`), `DEVDASHBOARD_APP_*`
(env contract, aspire or compose), `DEVDASHBOARD_ALLOWED_HOSTS` (Host allowlist in container
posture), `DEVDASHBOARD_TELEMETRY_OPTOUT`, `DEVDASHBOARD_NO_PROMOTION` (same as `--no-promotion`:
hides the promotion banner), `DEVDASHBOARD_RESOURCES_COLLAPSED` (same as `--resources-collapsed`:
Resources sidebar starts collapsed), `DEVDASHBOARD_NEWS_FEED_URL` (dev-only: replace the diagrid.io
product feed with a local file or URL, re-read every 5s; an invalid value fails startup — see
`docs/testing-promotion-banner.md`), and `DASH_CONTAINER_RUNTIME` (force `docker` / `podman`).

### `serve` boot sequence (`cmd/root.go` `runServe` → `cmd/serve.go` `assembleOptions`)

1. Resolve the mode and posture (`cmd/mode.go`): `resolveMode` validates
   `--mode`/`DEVDASHBOARD_MODE`; **container posture** = aspire mode with the
   `DEVDASHBOARD_APP_*` env contract present, **or** compose mode with the contract present
   *and* the process running in a container (`inContainer`: the image's
   `DEVDASHBOARD_IN_CONTAINER=true`, `/.dockerenv`, or `/run/.containerenv`), so a contract
   variable left in a host shell can't flip a host compose run. Posture drives the port/bind
   defaults (`resolveServeSettings`, flag > env > posture default), Host-guard relaxation,
   registry persistence, and browser auto-open. Aspire *without* the contract is a
   host-posture run filtered to Aspire-managed apps, and compose *without* container
   posture is the host docker-scan. `postureNotice` adds a banner line naming the chosen
   posture (and, in aspire container posture, the `DEVDASHBOARD_MODE=compose` hint).
2. Print the startup logo; `logging.New(verbose)` → set as the default `slog.Logger`.
3. Load the embedded SPA (`web.DistFS()`) and the component catalog (`metadata.Init()`).
4. Resolve the bind address and the browser URL (base-path aware).
5. Select discovery sources. Container posture branches first to the env-contract scanner
   (`NewContractScanner`, Source `aspire` or `compose` from the mode), so `sourcesFor` is
   never consulted and no container runtime is needed. Otherwise, by mode
   (`cmd/sources.go` `sourcesFor`): mode-unset runs
   every scanner; a filter mode runs exactly one (aspire host mode additionally wraps
   the service in `discovery.FilterAspire`). `compose` and `test-containers` **fail
   startup here** when no container runtime is found. The control-plane manager gets
   the matching family filter (`cpSourcesFor` → `controlplane.Sources`), and the mode
   is echoed to the SPA via the capabilities flags.
6. In host posture, resolve `~` (`os.UserHomeDir()`); if unavailable, warn and run with
   registry persistence disabled (features degrade to in-memory no-ops rather than writing
   a CWD-relative `.dapr/`). Container posture never persists the registry. The discovery
   service is wrapped in the `lifecycle.Overlay` (keeps stopped apps visible, hides cleared
   ones) and, for aspire host mode, `FilterAspire`.
7. `assembleOptions`: load the connection registry (`LoadRegistry`), build the lazy
   connection pool (`newConnPool`), build the reconciler, and **synchronously seed** it
   with one reconcile against the boot apps snapshot (so the active store is elected and
   pre-warmed before the first request). The discovery service is wrapped in a
   `reconcilingApps` decorator (see §4).
8. `server.New(addr, opts)` builds the chi router. In host posture, announce (and, on an
   interactive terminal, offer) an available update.
9. **Bind before announcing**: `srv.Listen()` fails a taken port with a friendly message
   (`listen_error.go`) before any banner is printed.
10. Print the banner (URL + telemetry notice), open the browser (unless `--no-open` or
    container posture), start serving in a goroutine, then block on `select`: server error
    → log + exit non-zero; signal → 5-second graceful `Shutdown`.

---

## 4. The reconciler — the heart of the backend

The reconciler (`cmd/reconciler.go`) is what turns "which apps are running" into "which
state store do we read workflows from." It implements the two interfaces the HTTP layer
depends on: `server.StoreRegistry` (list/add/edit/delete connections) and
`server.WorkflowBackend` (resolve a store id → a workflow service).

### Trigger: fingerprint-gated, single-flight

There is **no polling timer**. Every call to `apps.List()` — which the SPA drives by
polling `/api/apps`, `/api/actors`, `/api/subscriptions`, `/api/resources` — passes
through the `reconcilingApps` decorator (`cmd/reconciler.go`), which computes an
`appsFingerprint` (`cmd/derive.go`: an order-independent hash of app ids, resource paths and
config files, loaded state-store names, and running app ids, with sentinel bytes so group
boundaries can't collide). If
the fingerprint changed since the last reconcile, a background reconcile is spawned under a
CAS single-flight guard (`maybeReconcile`); concurrent polls skip and let the next one
catch up. Identical fingerprint → no work.

### What a reconcile does (`reconcile`)

1. `derivePaths()` computes: **resource scan paths** (`~/.dapr/components`, `~/.dapr`, each
   app's resource paths, and each app's Configuration **file** — never its directory, since
   the resources loader walks paths recursively), **state-store scan paths** (the explicit
   `--statestore` if set, else `~/.dapr/components` + app paths), the set of store-component
   **names loaded** by running apps, and the running apps' resource paths.
2. `statestore.Detect` + `DetectSecretStores` scan those paths for `Component` YAML of
   `state.*` type (multi-document YAML supported).
3. `secretKeyRef` metadata is resolved through local secret stores
   (`secretstores.local.file` / `secretstores.local.env`); resolved values are used to
   connect but are **never written to disk**.
4. Each detected store is auto-persisted to the registry via `UpsertAuto` (skipped if
   unchanged, so no needless disk churn).
5. `newStoreRegistry` (`cmd/workflow.go`) elects the **active** store by a 6-level
   precedence: app-provided + `actorStateStore="true"` → app-provided → loaded +
   `actorStateStore` → loaded → `actorStateStore` → first detected. ("App-provided" means
   the store's YAML lives under a running app's resource path.)
6. The active store is **pre-warmed** through the connection pool (context derived from the
   process context so shutdown aborts an in-flight dial).

### Connection registry (`cmd/registry.go`)

`ConnRegistry` owns `~/.dapr/dev-dashboard/connections.yaml` (`0600`, parent `0700`). Each
`ConnEntry` has a stable 12-char hex `ID` (hashed from the normalized path for `auto`
entries, from `"manual:"+name` for `manual` entries — so the two sources never collide and
ids survive restarts). Auto entries carry a `Path` (YAML re-read on connect); manual
entries carry inline `Metadata`. All writes go through an **atomic temp-file + rename**
`save()`; `Add`/`Update` reject duplicate manual names.

Every write stamps the entry's `UpdatedAt`. Removing an **auto** entry does not delete it —
it sets a durable `Dismissed` **tombstone**, so `UpsertAuto` never resurrects a connection
the user removed, across restarts included. The only thing that clears a tombstone is
`Undismiss`, called by the reconciler when the dismissed store is elected **active** again
(a store apps are actively using should reappear). The panel listing hides dismissed
entries and sorts active-first, then by recency (`sortStores` in `cmd/reconciler.go`).
Deleting the elected active store is refused outright with `server.ErrActiveStore`.

### Connection pool (`cmd/connpool.go`)

A lazy, identity-keyed cache of open state-store clients. `openOrGet` single-flights per
identity (a `done` channel per slot); a store opened while its slot was evicted or the pool
was closed is closed immediately rather than leaked; `evict` (on manual edit/delete) waits
for any in-flight open before closing. `Close` waits for all in-flight opens and
`errors.Join`s the results. The pool intentionally **retains** connections across active-
store changes — switching stores doesn't churn connections.

---

## 5. HTTP server + SPA (`pkg/server`, `web/embed.go`)

`server.NewRouter(opts)` (`pkg/server/server.go`) builds a `chi` router with two
middlewares — `middleware.Recoverer` and the custom `requestGuard` — then mounts the API
and the SPA. If `opts.BasePath` is set, everything mounts under a `chi` sub-router at that
prefix (the portability rule in action).

### Dependency injection

All domain services are passed in via `server.Options` (`BasePath`, `DistFS`, `Version`,
`Apps`, `ContainerLogs`, `Lifecycle`, `Backend`, `StateBackend`, `Stores`, `Resources`,
`News`, `ControlPlane`, `UpdateCheck`), plus serving settings (`TelemetryEnabled`,
`AllowNonLoopback`, `AllowedHosts`, `ListenPort`, `Capabilities`), assembled once in
`cmd/serve.go`. Handlers never construct services; they receive interfaces.

### Route table (`pkg/server/api.go` + per-domain files)

| Method | Path | Domain | Handler file |
|--------|------|--------|--------------|
| GET | `/api/health` | — | api.go |
| GET | `/api/version` | version | api.go |
| GET | `/api/metadata/components` | metadata | api.go (`HandleGetComponents`, ETag) |
| GET | `/api/statestores` | reconciler (StoreRegistry) | api.go |
| POST | `/api/statestores` | reconciler | api.go |
| PUT | `/api/statestores/{id}` | reconciler | api.go |
| DELETE | `/api/statestores/{id}` | reconciler | api.go |
| GET | `/api/apps` | discovery | apps.go |
| GET | `/api/apps/{appId}` | discovery | apps.go |
| GET | `/api/apps/{appId}/logs` | discovery + logs (SSE) | logs.go |
| POST | `/api/apps/{appId}/{target}/{action}` | lifecycle | apps.go |
| DELETE | `/api/apps/{appId}` | lifecycle (clear one inactive app) | apps.go |
| POST | `/api/apps/clear-inactive` | lifecycle | apps.go |
| POST | `/api/apps/{appId}/publish` | discovery (pub/sub test message) | apps.go |
| GET | `/api/apps/{appKey}/binarystore/{store}/file` | binarystore (read-only; `?key=&size=`) | binarystore.go |
| GET | `/api/actors` | discovery | actors.go |
| GET | `/api/subscriptions` | discovery | subscriptions.go |
| GET | `/api/workflows` | reconciler (WorkflowBackend) | workflows.go |
| GET | `/api/workflows/stats` | workflow | workflows.go |
| GET | `/api/workflows/appids` | workflow | workflows.go |
| GET | `/api/workflows/{appId}/{instanceId}` | workflow | workflows.go |
| POST | `/api/workflows/purge` | workflow (remover) | workflows.go |
| GET | `/api/state` | reconciler (StateBackend) | state.go |
| GET | `/api/state/record` | state | state.go |
| POST | `/api/state/record` | state (write) | state.go |
| GET | `/api/state/appids` | state | state.go |
| POST | `/api/state/delete` | state | state.go |
| GET | `/api/resources` | resources | resources.go |
| GET | `/api/resources/{kind}/{name}` | resources | resources.go |
| POST | `/api/resources/component/{id}/secret-value` | resources (secret reveal) | resources.go |
| GET | `/api/news` | news | news.go |
| GET | `/api/controlplane` | controlplane | controlplane.go |
| POST | `/api/controlplane/{name}/{action}` | controlplane | controlplane.go |
| GET | `/api/controlplane/{name}/logs` | controlplane (SSE) | controlplane.go |
| GET | `/api/update-check` | updatecheck | updatecheck.go |
| * | `/*` | SPA fallback | spa.go |

Errors use a shared `writeJSON(w, status, {"error": ...})` helper. Status mapping is
sentinel-based (`errors.Is`): e.g. store CRUD maps duplicate → 409, deleting the active
workflow store (`ErrActiveStore`) → 409, missing → 404, I/O → 500; control-plane maps
invalid action → 400, runtime unavailable → 503, exec failure → 502.

### Capabilities — per-posture feature gating (`pkg/server/server.go` `Capabilities`)

Not every route in the table above always exists. One binary serves two very different
postures, and a `Capabilities` struct (`Lifecycle`, `ControlPlane`, `Logs`, `Workflows`, `State`,
`SecretReveal`, `ContainerPosture`, plus a `Mode` echo of the `--mode` value) decides which feature surfaces are on. The
layer has three tiers:

1. **Decided at boot** (`cmd/root.go` `runServe`): host modes get `FullCapabilities()`
   with `Mode` set to the CLI value; **container posture** (aspire or compose) sets
   `ContainerPosture` and gets only `Workflows` and `State`, each only when a state store is
   configured, and `SecretReveal` is always off — inside the container there is no host
   process table for lifecycle, no docker socket for the control plane, and no `~/.dapr`
   log files to tail. Compose container posture additionally gets `Workflows` from the
   sidecar-gRPC source whenever an app is declared, with no store (Dapr 1.17+); `State`
   has no sidecar fallback and still needs `DEVDASHBOARD_STATESTORE_FILE`. Without a
   connection registry (container posture, or no home dir) `/api/statestores` lists the elected
   store read-only and add/edit/delete answer 409 (`ErrRegistryReadOnly`). A nil
   `Options.Capabilities` defaults to full host capabilities. `SecretReveal` is
   additionally forced off whenever the server binds a non-loopback
   address (`finalizeSecretReveal`).
2. **Enforced server-side** (`pkg/server/api.go`, `apps.go`): route *registration* is
   conditional — `caps.Workflows` gates the workflow routes, `caps.State` the state routes,
   `caps.ControlPlane` `/api/controlplane`, `caps.Logs` the app log stream,
   and `caps.Lifecycle` the app action route. This is the design rule to keep: **the JSON
   flags are advisory UX; absent routes are the real boundary.** A disabled feature is
   unroutable, not merely hidden. (The one exception is `SecretReveal`: the secret-value
   route stays registered but answers `403` when it is off.)
3. **Advertised to the SPA** (`pkg/server/spa.go` `serveIndex`): the struct is marshaled
   into the served `index.html` as `window.__DASH_CAPABILITIES__` (alongside the
   telemetry flag and version). The frontend reads it via `getCapabilities()`
   (`web/src/lib/capabilities.ts`, falling back to everything-on for the Vite dev server
   and tests); consumers include `router.tsx` (routes mount only for enabled features),
   `TopNav` (nav entries), `AppDetail` (lifecycle actions), and the mode-adaptive pages
   (`Logs` gates its static `dapr_*` fallback on `mode`; `ControlPlane` picks
   mode-specific empty-state copy).

**To add a feature route:** decide whether it works in container posture; if not, add a
flag to `Capabilities`, gate the route registration in `api.go`, and gate the SPA
surface via `getCapabilities()`.

### SPA embedding & fallback (`web/embed.go`, `pkg/server/spa.go`)

`//go:embed all:dist` bakes the built SPA into the binary; `DistFS()` returns it rooted at
`dist/`. `SPAHandler` strips the base path, serves a real file when one exists (regular
files only — directory auto-indexing is suppressed), returns 404 for missing paths that
have a file extension, and otherwise serves `index.html` (`Cache-Control: no-store`) so the
client router handles the route.

### Security: `requestGuard` (`pkg/server/middleware.go`)

Because the API can terminate workflows and stop containers, it is hardened against
DNS-rebinding / CSRF even though it binds to loopback. It has two postures:

- **Host posture** (default): every request's `Host` must be `localhost` / `127.0.0.1` /
  `::1` (any port); state-changing methods (POST/PUT/DELETE/PATCH) additionally require any
  present `Origin` to be loopback (any port, so the Vite dev server works).
- **Container posture** (`AllowNonLoopback`, aspire behind a proxy): the loopback Host check
  is dropped; if `DEVDASHBOARD_ALLOWED_HOSTS` is set, `Host` must be loopback or on that
  list. A present `Origin` on a mutating request must be normalized same-origin with the
  request `Host` (hostname + effective port).

Requests without an `Origin` (curl, CLI tools) pass in both postures. Non-conforming
requests get `403`.

### SSE streaming

Log endpoints (`logs.go`, `controlplane.go`) set `text/event-stream`, verify the
`http.Flusher`, and copy a line channel to the response as `data: <line>\n\n`, flushing
each and returning when the request context is cancelled.

---

## 6. Domain packages

### Discovery (`pkg/discovery`)

`Service.List(ctx)` returns `[]Instance`, one per running app/sidecar. The source of truth
is `StandaloneScanner`, wrapping `github.com/dapr/cli/pkg/standalone.List()` (the same
process-table scan as `dapr list`) — that supplies app id, ports (app/HTTP/gRPC), daprd &
CLI PIDs, created time, run-template, resource paths, and command. `standalone.List()` does
not report `--config`, so the scanner reads it from the daprd process's own command line
(gopsutil), resolving a relative path against daprd's cwd (and ignoring it when that cwd
can't be read); the CLI has already resolved a run template's `configFilePath` to an
absolute path. Each result is then
**enriched in parallel** (bounded worker pool) by:

- `GET /v1.0/metadata` (2s timeout) → runtime version, components, resiliency policies,
  HTTP endpoints, actors, subscriptions, enabled features, placement address, and
  `Extended` fields (app PID, command, log paths,
  run-template). Failure sets `MetadataOK=false` and degrades to scan-only data.
- `GET /v1.0/healthz` via `CheckHealth` → the health badge. **Computed on demand during
  each `List`, not by a background poller** — the badge's refresh cadence is whatever the
  SPA's polling interval is.
- Log-source resolution (`logsource.go`): for `dapr run`, `lsof` the process's stdout fd
  to find the backing file; for Aspire/DCP apps, parse the DCP session directory to locate
  the per-resource log files.

A second scanner, `ComposeSource` (`scan_compose.go`), discovers Dapr apps running under **docker compose**: it lists compose-labelled containers (`ps -q --filter label=com.docker.compose.project`), batch-inspects them, and treats any container whose argv invokes `daprd` as a sidecar — app id and ports come from the daprd flags, host-reachable ports from the published port bindings, and resource/config paths from the bind-mount table (host side). The paired app container is matched by compose service name (`-app-channel-address`, falling back to the app id). Sidecars without a published HTTP port are listed but marked `sidecarReachable=false` and skip health/metadata probes (the UI shows a publish-port hint). The compose scan is cached for ~2s behind a ~3s exec timeout. The scanner also exposes a per-project **endpoint map** (`ComposeEnv`) — compose service → published host ports, plus mount tables — which the reconciler uses to **translate** detected state-store addresses (e.g. `postgres-db:5432` → `localhost:5432`) at connect time via `statestore.Translate`; translation is in-memory only, never persisted. The same hook covers aspire mode when the dashboard runs as a container (`aspireContainer` in `cmd/mode.go`, passed to the reconciler as one flag): `translate` then rewrites loopback store hosts (`localhost`, `127.0.0.1`, `::1`) to `host.docker.internal` with the same port (`statestore.LoopbackHosts`), so a component written for a host `daprd` is reachable from the container. Compose container posture and an aspire host executable pass addresses through. Compose app logs stream from `docker logs -f` (`Options.ContainerLogs`) instead of file tailing.

A third scanner, `TestcontainersSource` (`scan_testcontainers.go`), discovers **Dapr Testcontainers** sessions (e.g. Spring Boot apps run with `mvn spring-boot:test-run` and `dapr-spring-boot-starter-test`): it lists `org.testcontainers=true`-labelled containers and keeps those whose argv invokes `daprd` (which naturally excludes ryuk/placement/scheduler helpers). The daprd container publishes its HTTP/gRPC ports to **random host ports on every run**, so port mappings are re-read each poll. Unlike compose, the paired app is a **host process** (reached via `host.testcontainers.internal`): enrichment probes the app port for liveness and resolves the listener's command and PID (`appproc.go`) for runtime inference, App PID, and uptime. The scanner also extracts the container's `--resources-path` YAML as a tar stream (`cp <id>:<dir> -`, `tar_extract.go` — no shell needed, distroless-safe; cached per container ID, evicted on departure, transient failures retried) and exposes it via `Files()` for the resources extras provider (see Resources below). Lifecycle actions are refused for these apps — ryuk owns the containers, the test process owns the app. All scanners are combined with `Merge` (one failing source never hides the others).

Which scanners run is decided by `--mode` (`cmd/sources.go` `sourcesFor`): unset merges all of the above (plus the env-contract scanner, `NewContractScanner` in `scan_contract.go`, when `DEVDASHBOARD_APP_COUNT` is set; it takes the `Source` label to stamp on results, `aspire` or `compose`, and also carries each app's sidecar gRPC address); `dapr-run`, `compose`, and `test-containers` run exactly one scanner each. `--mode aspire` without the env contract runs the standalone scan and wraps the **outermost** service (after the lifecycle overlay) in `FilterAspire` (`filter.go`), which keeps only instances flagged `IsAspire` by enrichment — the flag comes from the DCP-proxy heuristic (`appproc.go`), so it cannot be filtered at scan time.

Env-contract apps have no process or container to inspect, so enrichment works from the
sidecar alone. A compose contract app whose sidecar answers neither `/v1.0/healthz` nor
`/v1.0/metadata` is marked `SidecarReachable=false` (recovering on the next poll), which the
workflow layer uses to skip it without dialing. A contract app's status, compose or aspire (`contract_liveness.go`), comes
from a TCP probe of daprd's reported app port, reached at the sidecar's host when the channel
address is loopback (shared network namespace) and at the channel address otherwise; without a
port, a connected workflow worker (`workflows.connectedWorkers` in the metadata) means running.
With neither signal the status stays empty (unknown) rather than implying the app is up.


Derived fields include a human-friendly `Age` and an inferred runtime language.
**To add a per-app field:** add it to `Instance` (`types.go`), populate it in `enrich`
(`service.go`) from either the scan result or the parsed metadata, and it serializes
automatically.

### State store + workflows (`pkg/statestore`, `pkg/workflow`)

`statestore.Detect` parses `state.*` `Component` YAML; `statestore.New` builds a `Store`
(the `Keys` / `Get` / `BulkGet` / `Delete` / `Set` / `Close` interface) backed by
components-contrib for **Redis, PostgreSQL, SQLite, or MongoDB** (anything else → `ErrUnsupported`).
Workflow keys are actor-state keys shaped
`<appId>||dapr.internal.<ns>.<appId>.workflow||<instanceID>||<suffix>` (`keys.go`).

`workflow.Service` finds instances by listing metadata keys (`Keys` with a pattern), then
loads each one the way Dapr itself does: it reads the instance's **metadata record**, takes
`HistoryLength` from it (a `BackendWorkflowStateMetadata` proto, or legacy JSON from older
Dapr), builds the `history-000000…` keys directly, and fetches them plus `customStatus` in
one `BulkGet`. There is no per-instance key scan, which matters because `KeysLike` is a full
keyspace `SCAN` on Redis and a `LIKE` table scan on the SQL backends. A metadata record that
can't be trusted (missing, `{}`, zero length, undecodable, over Dapr's bound) falls back to
scanning that instance's keys. `BulkGet` (`pkg/statestore`) uses the backend's native bulk
read in chunks of 100 (one query per chunk on PostgreSQL, SQLite and MongoDB; bounded parallel
`Get`s on Redis). The history is decoded from durabletask protobuf (`decode.go`) into an
`Execution` (status, name, input/output, timestamps, parent instance, replay count, history
events).

`List` and `Stats` load instances on a bounded worker pool (8) and return the context error
when the request is cancelled. `List` supports status/search/child filters with
**loop-fill pagination** (keep fetching key-pages until a full page of matches, keys are
exhausted, or a bounded scan cap is hit — so a filter that matches nothing can't scan
unbounded). `Stats` and `AppIDs` aggregate across all instances.

**Summary cache** (`summary_cache.go`): the per-store service caches list/stats summaries,
validated against the instance's raw metadata bytes **and** its first history entry
(`history-000000`, read in the same bulk call). Dapr rewrites metadata on every save, and the
first entry carries the creation timestamp, so a purged-and-re-created instance with
identical metadata still misses. `Stats` prunes entries whose keys are gone; `Get` (the
detail page) never uses the cache; scan-fallback results are never cached. The cache holds at
most 20 000 summaries and is cleared on overflow. It lives on the service `buildStoreEntry`
builds once per opened store, so it goes away with that pool connection. `Remove` (`remove.go`) picks a mechanism by state:
terminate-then-purge or purge via the sidecar's Dapr workflow API when healthy, or a direct
state-store key-deletion **force** fallback when the sidecar is unreachable or `force` is
requested.

A second data source, `SidecarService` (`sidecar.go`), reads workflows **live from daprd's
gRPC workflow management API** (`ListInstanceIDs` / `FetchWorkflowMetadata` /
`GetInstanceHistory` via the durabletask-go client, Dapr ≥ 1.17; pre-1.17 sidecars map to a
version message). It works with any backing store — `state.in-memory` included — because
the sidecar itself answers; per-app gRPC calls are timeout-bounded and run in parallel, a
sidecar discovery already reports unreachable is never dialed (`SidecarEndpoint.Unreachable`),
and a failing app is skipped, never failing the page. Timeouts and connection failures map to
`ErrSidecarUnreachable` (a 503 naming the app). All-apps stats count an app the sidecar
answered for from the sidecar alone, so a store that is also that sidecar's actor store isn't
counted twice. `NewComposite` (`composite.go`) routes per app: apps the
sidecar source **owns** (Testcontainers apps always; contract-declared compose apps while
their sidecar is reachable, or always when no store is openable; every reachable non-aspire
sidecar with a gRPC port when no store is openable) read via gRPC, everything else via the
store. An app-scoped read of an owned app that the sidecar cannot answer (unreachable,
pre-1.17) falls back to the store, and keeps the sidecar outcome only if the store fails too;
all-apps queries merge both (sidecar wins collisions, first page only), and the no-store /
unreachable-store banners still fire when nothing is sidecar-eligible. "No store is
openable" covers the active store whether it is addressed as `?store=` (empty) or by its
id, so an active store of an unsupported type (e.g. `state.sqlserver`) or one that fails to
connect still lists the sidecar runs; the list result then carries `storeError` with the
reason, which the Workflows page shows as a note. `?store=sidecar` reads the sidecars with no
store at all; the page preselects it when the active store's type is `unsupported`. The
reconciler's `ServiceFor` builds this composite (`cmd/reconciler.go`); sidecar gRPC connections are
cached per address in a `SidecarPool` closed on shutdown. Connections are plaintext unless
the endpoint asks for TLS (`SidecarEndpoint.TLS`, from a contract app's
`DEVDASHBOARD_APP_<i>_DAPR_GRPC_TLS` or an `https` `DAPR_HTTP`), verified against the
system roots; TLS and plaintext connections to one address are cached separately
(`ConnFor`), and binary-store reads use the same flag.

`DEVDASHBOARD_APP_<i>_DAPR_GRPC` is not compose-only: aspire mode also dials it for actor
reminders and timers. When it is unset the address is derived from `DAPR_HTTP` (port 50001),
flagged `DaprGRPCDerived`, and an unreachable sidecar then names the variable to set (a
standalone result for the same app lends its real gRPC port when the two collide).
`DEVDASHBOARD_APP_<i>_APP_ADDR` (`host:port`) is where the dashboard reaches the app for
`/dapr/config` (actor idle timeout, reentrancy); without it the config row names the variable.

**To add a workflow field:** add it to the types (`types.go`) and extract it in
`decode.go`. **To add a store backend:** add a case in `statestore.New` and satisfy the
components-contrib `state.Store` (+ `KeysLiker`) interface.

### Workflow data references (`pkg/binarystore`)

Dapr 1.19 SDKs can replace large workflow payloads in history with a `{"$daprRef": {...}}`
envelope (store, key, size, sha256) pointing at a binary store component. The SPA detects the
envelope (`web/src/lib/daprRef.ts`) and `PayloadView` renders a card instead of the JSON; on
**Load** it calls `GET /api/apps/{appKey}/binarystore/{store}/file?key=&size=`. `pkg/binarystore`
opens the running app's sidecar gRPC port (cached per address) and streams
`GetBinaryFileAlpha1`, refusing anything over 1 MiB; the browser verifies the sha256. The path
is read-only (no `SetBinaryFile`/delete is exposed) and needs a running sidecar, so a stopped
app yields a "start the app" hint rather than an error.

### State records (`pkg/state`)

`pkg/state` reads, writes and deletes state-store records for the State page. It pages keys through
`statestore.Store.Keys`, classifies each key (app / workflow / actor) on key text alone, then
does **one bulk value read per page** via `statestore.RecordReader` — a metadata-preserving
companion to `Get`/`BulkGet` that keeps the etag and TTL expiry those two discard. Search and
the app filter are pushed into the `KeysLike` pattern with backslash escaping, so a literal
`_` does not act as a wildcard.

Unlike `pkg/workflow` there is **no sidecar fallback**: Dapr's HTTP State API cannot
enumerate keys, so a store that will not open (or a backend that does not implement
`RecordReader`) yields a service reporting `ErrNoStore` / `ErrNotBrowsable` rather than a
degraded read path. The optional-interface assertion happens in exactly one place,
`cmd/workflow.go:buildStoreEntry`; the reconciler's `StateFor` resolves the per-store service
for `/api/state`.

Writes (`Service.Set`, `POST /api/state/record`) compose the stored key from an app-id prefix
and a logical key via `state.ComposeKey`, so the API cannot be asked to write a three-segment
key that the listing would classify as actor state. The value is stored verbatim — no JSON
wrapping — and an existing key is refused with `ErrExists` (409) unless the request opts into
overwriting.

### App lifecycle (`pkg/lifecycle`)

`Manager.Do(key, target, action)` acts on a discovered app (`target` = app / daprd / all).
Compose apps map to their app and daprd containers and shell out to the container runtime
for start/stop/restart. Host (`dapr run`) apps support **stop** only: the manager snapshots
the processes, sends a terminate signal and escalates to kill. Start and restart are
refused outside compose, as are all actions on Testcontainers and Aspire-managed apps,
with `ErrUnsupported`. An orphaned sidecar (app gone) can only be stopped.

Stopped apps would vanish from a stateless process scan, so `Overlay` wraps the discovery
service: it keeps a `Registry` of apps the dashboard stopped (with their captured process
snapshot) and synthesizes stopped entries for them. `Dismiss` / `ClearInactive` suppress
fully-stopped entries; nothing on disk changes.

### Control plane (`pkg/controlplane`)

`New(src Sources)` resolves a container runtime — `DASH_CONTAINER_RUNTIME` override, else
`docker`, else `podman`, else none. The `Sources` selector (`Init`, `Compose` — derived
from `--mode` via `cpSourcesFor`) gates both which families `List` reports and which
names `Do`/`LogStream` accept: `dapr-run`/`aspire` show only the `dapr init` containers,
`compose` only the compose-run ones, `test-containers` the zero value (no control-plane
detection yet — honest empty list), and mode-unset both. `List()` probes reachability,
then `docker inspect` + `docker stats` each enabled container (the stats sampling is
skipped entirely when no names are enabled — a bare `docker stats` would sample every
container on the host): `dapr_scheduler` and `dapr_placement` are the **actionable**
self-hosted containers (`LiveServiceNames`). It returns status, health, port bindings,
memory, and log path per service. `List()` additionally detects compose containers whose
command is `placement`/`scheduler`, surfaces them with a `composeProject`, and
`Do`/`LogStream` accept the compose names discovered by the most recent `List` (still
never arbitrary names). `Do(name, action)` runs a
lifecycle verb **allowlisted** to `start`/`stop`/`restart` on the actionable names only
(`ValidAction` + `IsLiveName`). `LogStream` runs `docker logs -f --tail 200` and demuxes
stdout+stderr onto one channel for the SSE handler. **To add an action:** extend
`ValidAction`; to manage a new container, extend `LiveServiceNames`.

### Resources (`pkg/resources`)

Loads `Component`, `Configuration`, `Resiliency` and `HTTPEndpoint` YAML (multi-doc) from
the reconciler's scan paths (directories and single files), deduped by **canonical path**
(`CanonicalPath`: symlinks resolved, case-folded on Windows — daprd's cwd comes back
symlink-resolved while CLI-reported paths don't), merged with an **extras provider** — entries that exist outside
the host filesystem, today the YAML extracted from Testcontainers daprd containers. Extras
carry their raw YAML inline and a container-prefixed display path
(`crazy_lamport:/dapr-resources/kvstore.yaml`), so `Get` never reads a display path from
disk. **Load-bearing isolation rule:** extracted YAML feeds ONLY this resources service —
never `statestore.Detect`, the reconciler's paths, or store election. An extracted
`state.in-memory` component with `actorStateStore: true` would otherwise win the election
and break other apps' workflow views; a guard test
(`TestVirtualPathsDoNotFeedStoreDetection`) pins this. The HTTP layer enriches each
component, resiliency policy and HTTP endpoint with `LoadedBy` — which running apps loaded it — by
cross-referencing the names each sidecar reports in `/v1.0/metadata`. Metadata does not name
the Configuration, so a configuration's `LoadedBy` matches its canonical file path against
each app's `ConfigPath` instead (`loadedKey` / `loadedNames` in `pkg/server/resources.go`).
Resiliency entries also carry `scopes` and the parsed spec (policies + targets) for the
Resiliency page; HTTPEndpoint entries carry `scopes`, `baseUrl` and headers (secretKeyRef/envRef
headers keep the reference only, never the value). Components and HTTPEndpoints both carry
`SecretRefs` — each reference's resolution status from `pkg/secrets` (`ParseRefs` reads
component `spec.metadata` and HTTPEndpoint `spec.headers`) — but only components can reveal a
value or carry `SecretStoreInfo`. `Get` returns the raw YAML for the detail view. **To add a
resource kind:** extend the `Kind` type + `kindFromString`, the API validation in
`pkg/server/resources.go`, and `loadedNames` there if sidecar metadata reports the kind.

### Logs (`pkg/logs`)

`Tail(ctx, path, backfillLines, pollInterval)` returns a buffered line channel: it
backfills the last N lines, then polls, tracking a byte offset and carrying partial final
lines between ticks. It recovers from in-place truncation/rotation (offset reset + carry
discard when the file shrinks) and closes the channel on context cancel.

### News (`pkg/news`)

Proxies `https://www.diagrid.io/api/product-feed` behind `GET /api/news` so the SPA stays
same-origin. The cache is **stale-while-revalidate with singleflight and a negative TTL**:
fresh cache is served directly; a stale cache serves last-good immediately while one
background refresh runs; a failed fetch is remembered for a short negative TTL and never
evicts the last-good response. The response exposes one latest blog/report and the next
upcoming webinar/event, with UTM params appended to diagrid.io links.

It also carries the feed's optional `promotion` (`id`, `title`, `url` required; `text`, `cta`,
`startsAt`, `endsAt` optional), which drives the SPA's `PromoBanner`. The promotion is decoded
separately from the rest of the payload (`json.RawMessage`), so a malformed value drops only the
promotion, never the Resources content. It is dropped when a required field is missing, the URL
isn't http(s) or a date doesn't parse, and its `startsAt`/`endsAt` window is applied on every
`Get` rather than at fetch time, so it disappears at `endsAt` even while the feed is cached (a
date-only `endsAt` lasts through that UTC day). The feed source (production URL, or the
`DEVDASHBOARD_NEWS_FEED_URL` override) is resolved in `cmd/newsfeed.go`.

### Update check (`pkg/updatecheck`)

Resolves the latest GitHub release (reusing `pkg/selfupdate`'s resolver), compares it to
the running version with semver, and caches the result. Consumed by the CLI startup notice
and by `GET /api/update-check` for the web indicator. Fails silent; skipped for `dev`/source
builds.

### Metadata (`pkg/metadata`)

An embedded component-metadata catalog (`//go:embed component-metadata-bundle.json`)
processed once at `Init()` (filter deprecated, dedupe, sort) and served from
`GET /api/metadata/components` with an `ETag` and `If-None-Match` handling (weak validators
and comma lists supported). It drives the connection add/edit forms: pick a component type
→ pick an authentication profile → render its metadata fields. The bundle is the
`component-metadata-bundle.json` asset published on [dapr/components-contrib](https://github.com/dapr/components-contrib/releases)
releases; refresh it with `scripts/update-component-metadata-bundle.sh <tag>`. **To add a
catalog entry:** edit/regenerate the bundle JSON; no code change needed.

### Self-update / version / logging

`pkg/selfupdate` resolves the target release (latest via GitHub API or an explicit
version), downloads the platform archive (size-capped), verifies its SHA256 against the
release `checksums.txt`, extracts the binary, and atomically replaces the running
executable (rename on Unix; move-aside-and-swap on Windows). `pkg/version` holds the
build-time `Version`/`Commit`/`Date` (ldflags-injected) surfaced by `--version` and
`GET /api/version`. `pkg/logging` maps `--verbose` to an stderr slog text handler (a
discard handler otherwise); logs are grouped by `component=`
(`server`/`discovery`/`workflow`/`registry`/`reconciler`).

---

## 7. Frontend (`web/`)

React 19 + TypeScript + Vite, built to `web/dist` and embedded in the binary. `main.tsx`
mounts the provider stack: `QueryProvider` (TanStack Query) → `RefreshProvider` (global
polling) → `ConnectionProvider` (backend health) → `RouterProvider`. `App.tsx` is the shell (TopNav + collapsible ResourcesSidebar
+ routed `Outlet` + `CliDrawer` + `PromoBanner`), wrapped by a `SmallScreenGuard` (desktop-width UI) and route-level
error boundaries. The sidebar's collapsed state is deliberately not persisted, so Resources is
open on every start. `PromoBanner` (not rendered on `/replay`) floats in the feed's promotion
bottom-right; closed promotion ids are kept in localStorage (`devdash.promoDismissed`), so a
new `id` shows again, and the open tab re-checks `endsAt` itself.

### Routing (`router.tsx`)

Client-side History-API routing; the router `basename` and all API URLs derive from
`import.meta.env.BASE_URL` (the `DASH_BASE_PATH` build var), and the Go server falls back to
`index.html` for unknown paths. Pages: **Applications** (`/`), **AppDetail**
(`/apps/:appId`), **Workflows** + **WorkflowDetail**, **State** (`/state`), **Actors**,
**Subscriptions**, **ResourceList/Detail** (`/components`, `/configurations`),
**ComponentBuilder** (`/components/new`), **Resiliency** (`/resiliency`, discovered
policies) + **ResiliencyBuilder** (`/resiliency/new`), **HttpEndpoints** (`/http-endpoints`), **ControlPlane** (`/control-plane`),
and **Logs**. Feature-gated pages (Workflows, State, Logs, ControlPlane, lifecycle
surfaces) mount only when their server-injected capability flag is on — see
*Capabilities* in §5. The shell also hosts the **CLI drawer** (`CliDrawer`), a right-side
panel of Dapr CLI commands for the current page.

`/replay` is a hidden easter egg: REPLAY, a small runner game that teaches workflow
replay and determinism (Konami code or direct URL; not linked in the nav). It is the one
lazy route (`lazy: () => import('./pages/replay/Replay')`), so it ships as its own chunk.
It is browser-only: a pure, event-sourced engine in `pages/replay/engine/` (guarded by
`purity.test.ts`), a runtime state machine in `pages/replay/runtime/`, and its only
persistence is `localStorage` (`devdash.replay.*`). Design: `docs/specs/2026-09-29-replay-easter-egg-design.md`.
v2 adds safety layers (circuit breaker, ×3 boost, a RetryPolicy rewind), a fan-out level, level montages, a daily seed and shareable run codes: a run is reproducible from its *tape* (inputs by live tick plus the quantised random values), which is what a run code carries. Design: `docs/specs/2026-09-30-replay-gameplay-v2-design.md`. How the mechanics work and how to change them: `web/REPLAY.md`.

### Data fetching & live data

Every polling query is a TanStack Query hook (`src/hooks/`) that calls `fetchJSON`
(`lib/api.ts`) and takes its `refetchInterval` from the global `RefreshControl`
(`lib/refresh.tsx`: 1s/3s/5s/10s/Off, persisted). Query keys are conventional
(`['apps']`, `['apps', id]`, `['workflows', store, qs]`, `['workflow-stats', store, qs]`, …);
mutations invalidate by key prefix. `fetchJSON` accepts an optional `RequestInit`, and the
workflow hooks pass TanStack's `signal`, so a superseded request is aborted and its store work
stops server-side. Workflow Stats polls at `max(interval, 10s)` (`refetchMsAtLeast`). The
workflow list and stats keep the previous result as placeholder data while a new
filter/search/page loads **within the same store only** — a store switch shows the first-load
state, so another store's rows are never clickable or removable. `ConnectionProvider` (`lib/connection.tsx`) polls
`GET /api/health` at that same interval (fixed 30s fallback while refresh is paused/Off)
and mirrors the result into TanStack's `onlineManager`: two consecutive failures flip the
app offline — pausing every polling query until the next successful probe — and
`RefreshControl`'s beat dot turns red with a "Backend offline" label. Mutations default to
`networkMode: 'always'` so an action clicked while the backend is down fails fast through
its normal error path instead of queueing and firing on recovery. Pages gate on query errors rather than rendering stale
cache: when the workflow list fails, the Workflows page shows an error banner and clears
rows, selection, and pagination while the page chrome stays usable. Live logs use SSE via `useLogStream` (a monotonic `revision`
counter distinct from buffer length, and a `closed`-vs-`error` status) with
`useFollowScroll` for pin-to-bottom that survives the line-buffer cap.

### Reusable machinery

There is no UI component library: accessible primitives are built in-house and styled
with `theme.css`, and YAML/JSON are shown with small read-only highlighters
(`lib/yaml-highlight.tsx`, `lib/json-highlight.tsx`) rather than an editor like Monaco.
The two YAML builders share `components/wizard/` (Wizard/Stepper/StepNav),
`components/form/` (DialogShell + typed inputs), `YamlPreview`, and reducer-based form
state. Cross-cutting primitives: `useModalFocus` (focus trap + restore) behind `Modal` and
`ConfirmRemoveDialog`, `useToast`, `useComponentCatalog` (the metadata-driven schema),
and `lib/` helpers (`parseEnum`, `safeStorage`, `runtimeSwatch`, `download`, YAML
emit/highlight). UI conventions and their enforcement live in
[`web/STYLEGUIDE.md`](web/STYLEGUIDE.md) and `src/test/styleguide.test.ts` (component-table
freshness, hex-literal allowlist, className-prefix rules).

**To add a page:** add the page component under `src/pages/`, a data hook under
`src/hooks/` (mirror `useApps`), a `types/` entry, a route in `router.tsx`, and a nav entry
in `TopNav.tsx`. Style with `theme.css` tokens; document any new reusable component in the
styleguide.

---

## 8. End-to-end flows

- **An app appears:** SPA polls `/api/apps` → discovery merges the enabled scanners (process
  table via `standalone.List`, compose containers, Testcontainers containers, Aspire env
  contract) → enriches
  each with `/v1.0/metadata` + `/v1.0/healthz` in parallel → the `reconcilingApps`
  decorator fingerprints the app set and, if changed, kicks a background reconcile → the
  table renders.
- **Workflows load:** SPA polls `/api/workflows?store=<id>` → reconciler resolves the id to
  a workflow service (elected active store if empty) via the connection pool, composed with
  the sidecar-gRPC source (`NewComposite`) → store-backed apps enumerate + decode instances
  from the state store, sidecar-owned apps (Testcontainers; reachable contract-declared
  compose apps; all reachable sidecars when no store is openable) read live over gRPC →
  merged, paginated JSON.
- **A store is elected:** reconcile detects `state.*` components across scan paths, resolves
  secrets, upserts them into the registry, and elects the active one by the 6-level
  precedence, then pre-warms it.
- **Logs stream:** SPA opens an `EventSource` on `/api/apps/{id}/logs?source=…` → discovery
  resolves the log file path → `logs.Tail` backfills + polls the file → SSE lines →
  `useLogStream` buffers and `useFollowScroll` pins to bottom.

---

## 9. Extension quick reference

| Goal | Touch |
|------|-------|
| New API endpoint + domain | `pkg/<domain>/` (service + types), a router file in `pkg/server/`, a field in `server.Options`, wire it in `cmd/serve.go` `assembleOptions` |
| New per-app field | `pkg/discovery/types.go` + populate in `service.go` `enrich` |
| New state-store backend | case in `statestore.New` + satisfy components-contrib `state.Store`/`KeysLiker` |
| New workflow field | `pkg/workflow/types.go` + extract in `decode.go` |
| New control-plane action | extend `ValidAction` (+ `LiveServiceNames` for a new container) |
| New resource kind | `Kind` + `kindFromString` in `pkg/resources`, validation + `loadedNames` in `pkg/server/resources.go` |
| New CLI flag | declare + register in `cmd/root.go`, thread through `runServe` → `assembleOptions` |
| New CLI subcommand | add `cmd/<name>.go`, register in `NewRootCmd` |
| New SPA page | page + hook + type + route + nav entry (see §7) |
| Support a new discovery source | implement a `discovery.Scanner`, add a flag to `sourceSet` in `cmd/sources.go`, and append it to the `Merge` in `cmd/root.go` `runServe` |

---

## 10. Testing map

Four suites (see [CONTRIBUTING.md](CONTRIBUTING.md#testing) and [AGENTS.md](AGENTS.md#test) for
commands):

- **unit** (`//go:build unit`) + **web** (Vitest) — self-contained, the everyday gate.
- **integration** (`//go:build integration`) — state-store/workflow read paths and the
  assembled HTTP server. The store contract and the workflow parity test (new read path vs.
  a reimplemented scan loader) run against temp SQLite plus **real Redis, PostgreSQL and
  MongoDB containers** via testcontainers-go, and skip the container backends when no
  container runtime is available. Runs in CI; not part of `make test`.
- **e2e** (`//go:build e2e`) — drives a real `daprd`. Runs locally and, in CI, only through the
  manual `e2e` workflow (latest Dapr 1.18.x and 1.19.x). The compose and Testcontainers tests
  need Docker, the Aspire test needs .NET, Docker and `dapr init`; each skips when its prerequisite is
  missing. `TestComposeDiscovery` runs the binary on the host against the compose fixture;
  `TestComposeContainerPosture` runs the dashboard **image** as a service in that fixture
  (`fixtures/compose/dashboard.yaml`). The image build is invisible to Go's test cache, so run
  e2e with `-count=1`.

Go tests are build-tag-gated: a bare `go test ./...` runs nothing. Always pass `-tags`.

A workflow read benchmark, `BenchmarkWorkflowListStats` (integration tag, 2 000 instances per
backend), is run manually: `go test -tags integration -run '^$' -bench BenchmarkWorkflowListStats ./pkg/workflow`.

---

For the original design rationale, see
[`docs/specs/2026-06-25-dev-dashboard-design.md`](docs/specs/2026-06-25-dev-dashboard-design.md).
