package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/diagridio/dev-dashboard/pkg/discovery"
	"github.com/diagridio/dev-dashboard/pkg/secrets"
	"github.com/diagridio/dev-dashboard/pkg/server"
	"github.com/diagridio/dev-dashboard/pkg/state"
	"github.com/diagridio/dev-dashboard/pkg/statestore"
	"github.com/diagridio/dev-dashboard/pkg/workflow"
)

// Compile-time interface assertions.
var _ server.StoreRegistry = (*reconciler)(nil)
var _ server.WorkflowBackend = (*reconciler)(nil)
var _ server.StateBackend = (*reconciler)(nil)

// connectTimeout bounds a single state-store connection attempt during reconcile.
const connectTimeout = 15 * time.Second

// reconciler owns the apps-derived state: resource scan paths, the active-store
// election, the persisted connection registry, and the lazy connection pool. It
// re-derives this state when the apps fingerprint changes: auto-persisting each
// detected store to the registry and pre-warming the elected active store
// through the pool. It no longer owns a single connection or closers — the pool
// retains connections for the session.
type reconciler struct {
	// immutable after construction
	baseCtx        context.Context // process-lifetime context; cancelled on shutdown so in-flight dials abort
	apps           discovery.Service
	namespace      string
	homeDir        string
	stateStorePath string
	client         *http.Client
	registry       *ConnRegistry
	pool           *connPool
	degraded       storeEntry
	sidecarPool    *workflow.SidecarPool
	secretsSvc     secrets.Service
	// composeEnv returns the compose endpoint/mount context (nil = no compose).
	composeEnv func() discovery.ComposeEnv
	// extraResPaths are appended to the reconciler's resource scan paths on every
	// reconcile (DEVDASHBOARD_RESOURCES_PATH); nil when it isn't set. Actor
	// store matching treats its components as an explicit choice.
	extraResPaths []string
	// tcEnv returns the Testcontainers address context and tcFiles the
	// component files extracted from Testcontainers daprd containers (nil = no
	// Testcontainers scanner). They feed actor store matching only.
	tcEnv   func() discovery.TestcontainersEnv
	tcFiles func() []discovery.ExtractedFile
	// aspireContainer is set when the dashboard runs as a container in aspire
	// mode: translate then rewrites loopback store hosts to host.docker.internal.
	aspireContainer bool

	reconciling atomic.Bool // single-flight guard for background reconciles

	mu         sync.RWMutex
	fp         string
	resPaths   []string
	electedReg *storeRegistry // last election (for active() + the active flag)
	closed     bool
}

// newReconciler builds a reconciler. The registry and pool are injected (the
// pool already carries the opener used for connections). ctx is the
// process-lifetime base context: store-open contexts derive from it so that
// shutdown (Ctrl-C) aborts in-flight dials instead of blocking on them.
// composeEnv returns the compose endpoint/mount context; nil disables translation.
// tc and tcFiles supply the Testcontainers address context and extracted
// component files for actor store matching; nil when that scanner is off.
func newReconciler(ctx context.Context, apps discovery.Service, namespace, homeDir, stateStorePath string, client *http.Client, registry *ConnRegistry, pool *connPool, composeEnv func() discovery.ComposeEnv, extraResPaths []string, tc func() discovery.TestcontainersEnv, tcFiles func() []discovery.ExtractedFile) *reconciler {
	if ctx == nil {
		ctx = context.Background()
	}
	rc := &reconciler{
		baseCtx:        ctx,
		apps:           apps,
		namespace:      namespace,
		homeDir:        homeDir,
		stateStorePath: stateStorePath,
		client:         client,
		registry:       registry,
		pool:           pool,
		composeEnv:     composeEnv,
		extraResPaths:  extraResPaths,
		tcEnv:          tc,
		tcFiles:        tcFiles,
		// The degraded entry has a nil store: every operation fails with
		// ErrNoStore before any key/namespace resolution, so no appNS map.
		degraded:    buildStoreEntry(nil, namespace, client, apps, nil),
		sidecarPool: workflow.NewSidecarPool(),
	}
	// secrets.New closes over rc.Paths (the full resource path set), so it must
	// be built after rc exists — it cannot live inside the struct literal above.
	rc.secretsSvc = secrets.New(rc.Paths)
	return rc
}

// translate rewrites a compose-project store's connection metadata to
// host-reachable addresses. Non-compose stores (or no compose context) pass
// through unchanged. As an aspire container it instead rewrites loopback store
// hosts to host.docker.internal, where the host's loopback-bound stores answer.
// Applied at connect/display time only — never persisted.
func (rc *reconciler) translate(c statestore.Component) statestore.Component {
	if rc.aspireContainer {
		return statestore.Translate(c, statestore.LoopbackHosts("host.docker.internal"), nil)
	}
	if rc.composeEnv == nil || c.Path == "" {
		return c
	}
	env := rc.composeEnv()
	projName, ok := env.ProjectForPath(c.Path)
	if !ok {
		return c
	}
	proj := env.Projects[projName]
	hosts := func(host string, port int) (string, bool) {
		addr, err := env.Addrs.Resolve(projName, net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			return "", false
		}
		return addr, true
	}
	paths := func(p string) (string, bool) {
		return discovery.TranslateMountPath(proj.Mounts, p)
	}
	return statestore.Translate(c, hosts, paths)
}

// identity returns a secrets-free key for connection identity.
func identity(c *statestore.Component) string {
	if c == nil {
		return ""
	}
	return c.Name + "|" + c.Type + "|" + statestore.ConnInfo(*c)
}

// sameStore reports whether a and b are the same store for the "active"
// check. identity alone can't tell apart two same-named components of a type
// with no connection summary (ConnInfo is empty for unsupported types, e.g.
// two projects' "statestore" of type state.sqlserver), so when both come from
// a component file the file must match too. A manual entry has no path and
// still matches the active store by identity.
func sameStore(a, b *statestore.Component) bool {
	if a == nil || b == nil || identity(a) != identity(b) {
		return false
	}
	if a.Path == "" || b.Path == "" {
		return true
	}
	return normPath(a.Path) == normPath(b.Path)
}

// resolveComponentSecrets returns c.Metadata with every secretKeyRef applied,
// plus a one-sentence diagnostic naming the first unresolved reference (empty
// when everything resolved). The diagnostic is what the connections panel and
// the State page show instead of an opaque dial failure.
func resolveComponentSecrets(svc secrets.Service, c statestore.Component) (map[string]string, string) {
	out := make(map[string]string, len(c.Metadata)+len(c.SecretRefs))
	for k, v := range c.Metadata {
		out[k] = v
	}
	if len(c.SecretRefs) == 0 || svc == nil {
		return out, ""
	}
	// Sort field names so the reported issue is deterministic across runs.
	fields := make([]string, 0, len(c.SecretRefs))
	for f := range c.SecretRefs {
		fields = append(fields, f)
	}
	sort.Strings(fields)

	var issue string
	for _, field := range fields {
		ref := c.SecretRefs[field]
		kind := ref.Kind
		if kind == "" {
			kind = "secretKeyRef" // zero value: refs built before envRef support
		}
		res := svc.Resolve(context.Background(), c.SecretStore, secrets.Ref{
			Kind: kind, Name: ref.Name, Key: ref.Key,
		})
		if res.Status == secrets.StatusResolved {
			out[field] = res.Value
			continue
		}
		if issue == "" {
			issue = fmt.Sprintf("%s unresolved (%s): %s", field, res.Status, res.Detail)
		}
	}
	return out, issue
}

// reconcile is NOT safe for concurrent use: callers MUST ensure only one
// reconcile runs at a time (the reconcilingApps decorator's single-flight guard
// and the synchronous boot seed are the only callers). It re-derives state from
// apps: detect + resolve stores, auto-persist them to the registry, elect the
// active store, and pre-warm it through the pool. fp is the precomputed
// fingerprint for apps.
func (rc *reconciler) reconcile(apps []discovery.Instance, fp string) {
	log := slog.Default().With("component", "reconciler")
	resPaths, scanPaths, loaded, appPaths := derivePaths(apps, rc.homeDir, rc.stateStorePath, rc.extraResPaths)

	// Publish resPaths before detecting/resolving secrets below: rc.secretsSvc
	// closes over rc.Paths, which reads rc.resPaths. Without this, the
	// detect/resolve loop below would run against last cycle's paths — nil on
	// the very first, synchronous boot reconcile — so secret resolution would
	// find zero stores. Bail out under the closed guard before doing any work.
	rc.mu.Lock()
	if rc.closed {
		rc.mu.Unlock()
		return
	}
	rc.resPaths = resPaths
	rc.mu.Unlock()

	detected, err := statestore.Detect(scanPaths)
	if err != nil {
		log.Warn("state-store detection failed", "err", err)
	}
	for i := range detected {
		resolved, issue := resolveComponentSecrets(rc.secretsSvc, detected[i])
		detected[i].Metadata = resolved
		if issue != "" {
			log.Warn("unresolved secret reference", "store", detected[i].Name, "issue", issue)
		}
		// Auto-persist every detected store as a path-ref. Persist the YAML path,
		// not the resolved metadata, so no secrets land in the registry file.
		if rc.registry != nil {
			if err := rc.registry.UpsertAuto(ConnEntry{
				Name: detected[i].Name, Type: detected[i].Type, Source: SourceAuto, Path: detected[i].Path,
			}); err != nil {
				log.Warn("auto-persist store failed", "store", detected[i].Name, "err", err)
			}
		}
	}

	newReg := newStoreRegistry(detected, loaded, appPaths)

	rc.undismissActive(newReg.active())
	// A store a running app provides must never stay hidden — even when it is
	// not the one elected active (undismissActive only rescues the elected
	// store). loaded/appPaths are already running-only (see derivePaths), so
	// "app-provided" here means "provided by a running app".
	rc.undismissAppProvided(detected, loaded, appPaths)

	rc.mu.Lock()
	if rc.closed {
		rc.mu.Unlock()
		return
	}
	// resPaths was already published above, before secret resolution ran; only
	// electedReg/fp are new here.
	rc.electedReg, rc.fp = newReg, fp
	rc.mu.Unlock()

	// Pre-warm the elected active store through the pool. The pool retains it;
	// it is never closed when the active store later changes.
	// The open context derives from baseCtx so shutdown aborts in-flight dials.
	if active := newReg.active(); active != nil && rc.pool != nil {
		octx, cancel := context.WithTimeout(rc.baseCtx, connectTimeout)
		defer cancel()
		if _, err := rc.pool.openOrGet(octx, rc.translate(*active)); err != nil {
			log.Warn("pre-warm active store failed", "store", active.Name, "err", err)
		}
	}
	log.Info("reconciled derived state", "activeStore", identity(newReg.active()), "detected", len(detected))
}

// undismissActive clears the dismissal tombstone for the elected active store
// so it reappears in the panel: the user's running apps are actively using it.
// nil active, pathless components, and a nil registry are no-ops.
func (rc *reconciler) undismissActive(active *statestore.Component) {
	if rc.registry == nil || active == nil || active.Path == "" {
		return
	}
	if err := rc.registry.Undismiss(active.Path); err != nil {
		slog.Default().With("component", "reconciler").Warn("un-dismiss active store failed", "store", active.Name, "err", err)
	}
}

// undismissAppProvided clears the dismissal tombstone for every detected store
// a running app provides: loaded by name AND located under a running app's
// resource path (the same "app-provided" test the election uses). Because
// loaded/appPaths are running-only, this rescues stores a live app is using
// but that lost election to another store, which undismissActive alone misses.
// A nil registry is a no-op.
func (rc *reconciler) undismissAppProvided(detected []statestore.Component, loaded map[string]bool, appPaths []string) {
	if rc.registry == nil {
		return
	}
	log := slog.Default().With("component", "reconciler")
	for i := range detected {
		c := detected[i]
		if c.Path == "" || !loaded[c.Name] || !pathUnder(c.Path, appPaths) {
			continue
		}
		if err := rc.registry.Undismiss(c.Path); err != nil {
			log.Warn("un-dismiss app-provided store failed", "store", c.Name, "err", err)
		}
	}
}

// activeComponent returns the elected active component, or nil if none.
func (rc *reconciler) activeComponent() *statestore.Component {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	if rc.electedReg == nil {
		return nil
	}
	return rc.electedReg.active()
}

// autoDetection is a per-call memo of Detect results over a set of auto-entry
// paths, so Stores() walks the YAML files once per call instead of once per
// auto entry. It is built, used, and discarded within a single call — no
// cross-request caching.
type autoDetection struct {
	components []statestore.Component
}

// detectAuto runs component detection over paths once.
func detectAuto(paths []string, log *slog.Logger) *autoDetection {
	detected, err := statestore.Detect(paths)
	if err != nil {
		log.Warn("state-store detection failed", "paths", paths, "err", err)
	}
	return &autoDetection{components: detected}
}

// componentForEntry builds the statestore.Component for a registry entry.
// Manual entries use their inline metadata; auto entries are matched against
// det (a detection covering the entry's path — pass nil to detect just this
// entry's path) and 2a-resolved. A missing/unreadable YAML yields a bare
// component (connect will error). The second return is the secret-resolution
// issue sentence (empty when everything resolved, or the entry is manual, or
// the YAML was missing) — see resolveComponentSecrets.
func (rc *reconciler) componentForEntry(e ConnEntry, det *autoDetection) (statestore.Component, string) {
	if e.Source == SourceManual {
		return rc.translate(statestore.Component{Name: e.Name, Type: e.Type, Metadata: e.Metadata}), ""
	}
	log := slog.Default().With("component", "reconciler")
	if det == nil {
		det = detectAuto([]string{e.Path}, log)
	}
	for i := range det.components {
		c := det.components[i]
		if c.Path != e.Path && !(c.Name == e.Name && underScanPath(c.Path, e.Path)) {
			continue
		}
		resolved, issue := resolveComponentSecrets(rc.secretsSvc, c)
		if issue != "" {
			log.Warn("unresolved secret reference", "store", c.Name, "issue", issue)
		}
		c.Metadata = resolved
		return rc.translate(c), issue
	}
	// YAML missing/unreadable: return a bare component (connect will error).
	return statestore.Component{Name: e.Name, Type: e.Type, Path: e.Path}, ""
}

// underScanPath reports whether compPath (always absolute — Detect abs-olutes
// it) was found by walking scanPath. It keeps name-fallback matches scoped to
// the entry's own path when a shared detection covers several entries' paths.
func underScanPath(compPath, scanPath string) bool {
	abs, err := filepath.Abs(scanPath)
	if err != nil {
		abs = scanPath
	}
	if compPath == scanPath || compPath == abs {
		return true
	}
	rel, err := filepath.Rel(abs, compPath)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// componentFor resolves a registry entry id to a built statestore.Component.
// auto entries are re-read from their YAML path and 2a-resolved; manual entries
// use their inline metadata. ok=false means no registry entry with that id.
func (rc *reconciler) componentFor(id string) (statestore.Component, bool) {
	if rc.registry == nil {
		// No registry (container posture): the addressable stores are the
		// elected ones Stores() lists, under the same auto-entry ids, plus the
		// actor stores matched under DEVDASHBOARD_RESOURCES_PATH (never listed).
		if active := rc.activeComponent(); active != nil && entryID(SourceAuto, normPath(active.Path)) == id {
			return *active, true
		}
		for _, c := range rc.resourcesPathComponents() {
			if entryID(SourceAuto, normPath(c.Path)) == id {
				return c, true
			}
		}
		return statestore.Component{}, false
	}
	for _, e := range rc.registry.List() {
		if e.ID == id {
			comp, _ := rc.componentForEntry(e, nil)
			return comp, true
		}
	}
	// Actor stores matched under DEVDASHBOARD_RESOURCES_PATH (never listed).
	for _, c := range rc.resourcesPathComponents() {
		if entryID(SourceAuto, normPath(c.Path)) == id {
			return c, true
		}
	}
	return statestore.Component{}, false
}

// ptr returns a pointer to c (used to convert a value to *Component for identity).
func ptr(c statestore.Component) *statestore.Component { return &c }

// Stores satisfies server.StoreRegistry. It returns ALL registry entries (auto
// ∪ manual) with Source set and the elected active store flagged. The list
// opens NO DB connections: for each entry it builds the component (auto: read +
// resolve its YAML; manual: inline metadata) and computes the secrets-free
// ConnInfo — a file read, never a connect. A missing YAML yields an empty
// Connection (unreachable), not an error.
func (rc *reconciler) Stores() []server.StoreInfo {
	if rc.registry == nil {
		// No registry (container posture): list the elected store read-only so
		// the Workflows and State pages can address it.
		rc.mu.RLock()
		defer rc.mu.RUnlock()
		if rc.electedReg == nil {
			return []server.StoreInfo{}
		}
		return rc.electedReg.Stores()
	}
	var active *statestore.Component
	if a := rc.activeComponent(); a != nil {
		active = ptr(rc.translate(*a))
	}
	entries := rc.registry.List()
	// Detect all auto-entry paths in one pass and share the result across
	// entries; without this every entry re-walked its YAML path (and the old
	// componentFor(e.ID) re-scanned the whole registry per entry: O(n²)).
	det := rc.detectRegistry(entries)
	out := make([]server.StoreInfo, 0, len(entries))
	for _, e := range entries {
		if e.Dismissed {
			continue
		}
		comp, issue := rc.componentForEntry(e, det)
		out = append(out, server.StoreInfo{
			ID:          e.ID,
			Name:        e.Name,
			Type:        e.Type,
			Source:      e.Source,
			Path:        e.Path,
			Active:      sameStore(&comp, active),
			Connection:  statestore.ConnInfo(comp),
			UpdatedAt:   e.UpdatedAt,
			SecretIssue: issue,
			Unsupported: !statestore.Supported(e.Type),
		})
	}
	sortStores(out)
	return out
}

// sortStores orders panel entries: the active store first, then most recently
// added/updated, then name as a deterministic tie-break. Zero timestamps
// (entries written before updatedAt existed) sort last.
func sortStores(out []server.StoreInfo) {
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].Name < out[j].Name
	})
}

// AddStore satisfies server.StoreRegistry: adds a manual connection. The
// registry assigns its stable id from the name. A duplicate name is reported
// with a user-facing message (the API surfaces err.Error() in the 400 body).
func (rc *reconciler) AddStore(name, typ string, metadata map[string]string) error {
	if rc.registry == nil {
		return server.ErrRegistryReadOnly
	}
	err := rc.registry.Add(ConnEntry{Name: name, Type: typ, Source: SourceManual, Metadata: metadata})
	if errors.Is(err, os.ErrExist) {
		// Keep the sentinel in the chain: the API maps it to 409 via errors.Is.
		return fmt.Errorf("a connection named %q already exists: %w", name, os.ErrExist)
	}
	return err
}

// UpdateStore satisfies server.StoreRegistry: edits the manual connection with
// the given id, evicts its pooled connection (resolved before the update) so the
// next select reconnects with new metadata, and returns the recomputed id.
func (rc *reconciler) UpdateStore(id, name, typ string, metadata map[string]string) (string, error) {
	if rc.registry == nil {
		return "", server.ErrRegistryReadOnly
	}
	oldComp, hadOld := rc.componentFor(id)
	newID, err := rc.registry.Update(ConnEntry{ID: id, Name: name, Type: typ, Source: SourceManual, Metadata: metadata})
	if err != nil {
		return "", err
	}
	if hadOld && rc.pool != nil {
		rc.pool.evict(oldComp)
	}
	return newID, nil
}

// DeleteStore satisfies server.StoreRegistry: removes (manual) or tombstones
// (auto) the entry with the given id and evicts its pooled connection if open.
// The elected active store is refused with server.ErrActiveStore — running
// apps are using it — which the API maps to 409.
func (rc *reconciler) DeleteStore(id string) error {
	if rc.registry == nil {
		return server.ErrRegistryReadOnly
	}
	comp, ok := rc.componentFor(id)
	if ok {
		if active := rc.activeComponent(); active != nil && identity(&comp) == identity(ptr(rc.translate(*active))) {
			return server.ErrActiveStore
		}
	}
	if err := rc.registry.Delete(id); err != nil {
		return err
	}
	if ok && rc.pool != nil {
		rc.pool.evict(comp)
	}
	return nil
}

// sidecarEndpoints returns the sidecar-sourced app endpoints under the current
// selection rule. Testcontainers apps are always eligible (their store lives
// inside the container and is never host-readable). Contract-declared apps
// (explicit in-network gRPC address) are eligible while their sidecar is
// reachable, and also when unreachable if no store is openable; with a store
// up, an unreachable contract sidecar defers to the store. When includeAll is
// true (no openable active store), every
// reachable non-aspire sidecar with a gRPC endpoint becomes eligible. The list
// is computed per query from live discovery so re-published random ports apply
// immediately.
func (rc *reconciler) sidecarEndpoints(includeAll bool) workflow.EndpointsFunc {
	return func(ctx context.Context) []workflow.SidecarEndpoint {
		if rc.apps == nil {
			return nil
		}
		apps, err := rc.apps.List(ctx)
		if err != nil {
			return nil
		}
		var eps []workflow.SidecarEndpoint
		seen := map[string]bool{}
		for _, in := range apps {
			addr := in.GRPCAddr()
			if addr == "" || seen[in.AppID] {
				continue
			}
			// Aspire apps are never sidecar-sourced. This is checked first and
			// unconditionally: the contract scanner sets DaprGRPCAddr for aspire
			// posture too, so folding it into the includeAll clause below would
			// silently admit them.
			if in.Source == discovery.SourceAspire {
				continue
			}
			// A contract-declared app carries its own gRPC address and is
			// sidecar-sourced while its sidecar is reachable. When it is not,
			// it stays eligible only if no store is openable (the sidecar is
			// then the sole source); otherwise the store serves its workflows.
			contract := in.DaprGRPCAddr != ""
			include := in.Source == discovery.SourceTestcontainers ||
				(contract && (in.SidecarReachable || includeAll)) ||
				(includeAll && in.SidecarReachable)
			if !include {
				continue
			}
			seen[in.AppID] = true
			// Only contract apps carry a probed reachability (the discovery
			// service flips SidecarReachable when health and metadata both
			// fail); flag them so all-apps reads skip them without dialing.
			eps = append(eps, workflow.SidecarEndpoint{
				AppID:       in.AppID,
				Addr:        addr,
				Unreachable: contract && !in.SidecarReachable,
				TLS:         in.DaprGRPCTLS,
			})
		}
		return eps
	}
}

// resolveComponent maps a registry entry id to the component to open. degraded
// reports the no-store case (no active store elected); known is false for an
// unrecognised id.
func (rc *reconciler) resolveComponent(id string) (comp statestore.Component, degraded, known bool) {
	if id == "" {
		active := rc.activeComponent()
		if active == nil {
			return statestore.Component{}, true, true
		}
		comp = *active
	} else if strings.HasPrefix(id, tcSource+"-") {
		// An extracted Testcontainers actor store: translated through the
		// Testcontainers address table, never the compose one.
		c, ok := rc.tcComponentFor(id)
		return c, false, ok
	} else {
		c, ok := rc.componentFor(id)
		if !ok {
			return statestore.Component{}, false, false
		}
		comp = c
	}
	// Apply compose address translation (no-op for non-compose stores) so the
	// pool key matches the pre-warmed translated entry and the dial uses the
	// host-reachable address rather than the in-container service name.
	return rc.translate(comp), false, true
}

// StateFor satisfies server.StateBackend.
//
// Unlike ServiceFor there is no sidecar composition: Dapr's HTTP State API
// cannot enumerate keys, so a store that will not open has no fallback and the
// unreachable service is the final answer.
func (rc *reconciler) StateFor(id string) (state.Service, bool) {
	comp, degraded, known := rc.resolveComponent(id)
	if !known {
		return nil, false
	}
	if degraded {
		return rc.degraded.state, true
	}
	// Derive from baseCtx so shutdown aborts an in-flight dial here too.
	octx, cancel := context.WithTimeout(rc.baseCtx, connectTimeout)
	defer cancel()
	e, err := rc.pool.openOrGet(octx, comp)
	if err != nil {
		return state.NewUnreachable(comp.Name, statestore.ConnInfo(comp), err), true
	}
	return e.state, true
}

// baseServiceFor resolves the store-backed service exactly as ServiceFor
// historically did. storeUp reports whether a store actually opened (false
// for the degraded no-store entry and the unreachable service); active
// reports whether id addresses the elected active store (always true for "").
func (rc *reconciler) baseServiceFor(id string) (svc workflow.Service, rem server.WorkflowRemover, storeUp, active, known bool) {
	comp, degraded, known := rc.resolveComponent(id)
	if !known {
		return nil, nil, false, false, false
	}
	if degraded {
		return rc.degraded.svc, rc.degraded.rem, false, true, true
	}
	active = id == ""
	if a := rc.activeComponent(); !active && a != nil {
		active = sameStore(&comp, ptr(rc.translate(*a)))
	}

	// Derive from baseCtx so shutdown aborts an in-flight dial here too.
	octx, cancel := context.WithTimeout(rc.baseCtx, connectTimeout)
	defer cancel()
	e, err := rc.pool.openOrGet(octx, comp)
	if err != nil {
		// Known store, unreachable: surface the store-specific open failure
		// (unsupported type or connection error), not the no-store message.
		return workflow.NewUnreachableService(comp.Name, statestore.ConnInfo(comp), err),
			rc.degraded.rem, false, active, true
	}
	return e.svc, e.rem, true, active, true
}

// ServiceFor satisfies server.WorkflowBackend. The store-backed service is
// composed with the sidecar-gRPC source: testcontainers apps always read via
// their sidecar; when the active store is missing or unopenable (whether
// addressed as "" or by its id), every reachable sidecar with a gRPC port
// becomes sidecar-sourced.
//
// The argument is a registry entry id (the ?store= value), never a name.
//   - id == "" -> the elected active store, pre-warmed via the pool. If no store
//     is elected, the degraded (ErrNoStore) entry. If a store IS elected but the
//     pool cannot open it, the unreachable service (ErrStoreUnreachable).
//   - id == server.SidecarStoreID -> no store at all: every reachable sidecar.
//   - id matches a registry entry -> build its component and connect via the
//     pool; on open failure, the unreachable service.
//   - unknown id -> ok=false.
func (rc *reconciler) ServiceFor(id string) (workflow.Service, server.WorkflowRemover, server.TargetResolver, bool) {
	if id == server.SidecarStoreID {
		svc := workflow.NewComposite(rc.degraded.svc, rc.sidecarPool.Service(rc.sidecarEndpoints(true)))
		return svc, rc.degraded.rem, newTargetResolver(rc.apps, svc), true
	}
	baseSvc, rem, storeUp, active, known := rc.baseServiceFor(id)
	if !known {
		return nil, nil, nil, false
	}
	sc := rc.sidecarPool.Service(rc.sidecarEndpoints(active && !storeUp))
	svc := workflow.NewComposite(baseSvc, sc)
	return svc, rem, newTargetResolver(rc.apps, svc), true
}

// Paths returns the current resource scan paths (provider for resources.New).
func (rc *reconciler) Paths() []string {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	out := make([]string, len(rc.resPaths))
	copy(out, rc.resPaths)
	return out
}

// fingerprint returns the last reconciled apps fingerprint.
func (rc *reconciler) fingerprint() string {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	return rc.fp
}

// maybeReconcile schedules a background reconcile when the apps fingerprint has
// changed and no reconcile is already in flight (single-flight). It never blocks
// the caller and never opens connections on the caller's goroutine.
func (rc *reconciler) maybeReconcile(apps []discovery.Instance) {
	fp := appsFingerprint(apps)
	if fp == rc.fingerprint() {
		return
	}
	if !rc.reconciling.CompareAndSwap(false, true) {
		return // a reconcile is already running; the next poll will catch up
	}
	go func() {
		defer rc.reconciling.Store(false)
		rc.reconcile(apps, fp)
	}()
}

// Close closes the connection pool and prevents further reconciles.
func (rc *reconciler) Close() error {
	rc.mu.Lock()
	rc.closed = true
	rc.mu.Unlock()
	if rc.sidecarPool != nil {
		_ = rc.sidecarPool.Close()
	}
	if rc.pool != nil {
		return rc.pool.Close()
	}
	return nil
}

// reconcilingApps decorates a discovery.Service so every List fires a
// fingerprint-gated, single-flight reconcile. Get is a pass-through; the
// frontend polls List, which is sufficient to drive reconciliation.
type reconcilingApps struct {
	inner discovery.Service
	rc    *reconciler
}

func (d reconcilingApps) List(ctx context.Context) ([]discovery.Instance, error) {
	apps, err := d.inner.List(ctx)
	if err == nil {
		d.rc.maybeReconcile(apps)
	}
	return apps, err
}

func (d reconcilingApps) Get(ctx context.Context, appID string) (discovery.Instance, error) {
	return d.inner.Get(ctx, appID)
}

// detectRegistry runs one auto-detection pass over the distinct paths of all
// live auto entries. It returns nil when there are none.
func (rc *reconciler) detectRegistry(entries []ConnEntry) *autoDetection {
	var autoPaths []string
	seen := map[string]bool{}
	for _, e := range entries {
		if e.Source != SourceManual && !e.Dismissed && !seen[e.Path] {
			seen[e.Path] = true
			autoPaths = append(autoPaths, e.Path)
		}
	}
	if len(autoPaths) == 0 {
		return nil
	}
	return detectAuto(autoPaths, slog.Default().With("component", "reconciler"))
}
