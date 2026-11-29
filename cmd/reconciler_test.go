//go:build unit

package cmd

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/diagridio/dev-dashboard/pkg/addrmap"
	"github.com/diagridio/dev-dashboard/pkg/discovery"
	"github.com/diagridio/dev-dashboard/pkg/server"
	"github.com/diagridio/dev-dashboard/pkg/statestore"
	"github.com/diagridio/dev-dashboard/pkg/workflow"
	"github.com/stretchr/testify/require"
)

// countingStore is a minimal statestore.Store that tracks Close calls.
type countingStore struct {
	closes *atomic.Int32
}

func (s countingStore) Keys(context.Context, string, string, int) ([]string, string, error) {
	return nil, "", nil
}
func (s countingStore) Get(context.Context, string) ([]byte, error) { return nil, nil }
func (s countingStore) BulkGet(context.Context, []string) (map[string][]byte, error) {
	return map[string][]byte{}, nil
}
func (s countingStore) Delete(context.Context, string) error      { return nil }
func (s countingStore) Set(context.Context, string, []byte) error { return nil }
func (s countingStore) Close() error {
	if s.closes != nil {
		s.closes.Add(1)
	}
	return nil
}

// fakeOpener counts opens and hands back a minimal no-op store.
type fakeOpener struct {
	opens int32
}

func (o *fakeOpener) open(_ context.Context, _ statestore.Component) (statestore.Store, error) {
	atomic.AddInt32(&o.opens, 1)
	return countingStore{closes: new(atomic.Int32)}, nil
}

// seedAutoComponentYAML writes a minimal sqlite component YAML and returns its abs path.
func seedAutoComponentYAML(t *testing.T, dir, name, db string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	y := "apiVersion: dapr.io/v1alpha1\nkind: Component\nmetadata:\n  name: " + name +
		"\nspec:\n  type: state.sqlite\n  version: v1\n  metadata:\n  - name: connectionString\n    value: " + db + "\n"
	p := filepath.Join(dir, name+".yaml")
	require.NoError(t, os.WriteFile(p, []byte(y), 0o644))
	abs, err := filepath.Abs(p)
	require.NoError(t, err)
	return abs
}

func TestReconciler_ServiceForRouting(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	// An auto entry referencing a real component YAML on disk, a manual entry,
	// and a second auto entry with the SAME name as the first but a different
	// path (to prove distinct ids resolve independently).
	autoPath := seedAutoComponentYAML(t, dir, "autostore", filepath.Join(dir, "auto.db"))
	autoPath2 := seedAutoComponentYAML(t, filepath.Join(dir, "proj2"), "autostore", filepath.Join(dir, "auto2.db"))
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "autostore", Type: "state.sqlite", Source: SourceAuto, Path: autoPath}))
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "autostore", Type: "state.sqlite", Source: SourceAuto, Path: autoPath2}))
	require.NoError(t, reg.Add(ConnEntry{Name: "manualstore", Type: "state.sqlite", Source: SourceManual,
		Metadata: map[string]string{"connectionString": filepath.Join(dir, "manual.db")}}))

	// Resolve the assigned ids from the registry (don't duplicate the hash logic).
	ids := map[string]string{} // path-or-name -> id
	for _, e := range reg.List() {
		switch e.Source {
		case SourceManual:
			ids["manualstore"] = e.ID
		default:
			ids[e.Path] = e.ID
		}
	}
	require.NotEqual(t, ids[autoPath], ids[autoPath2], "same name + different paths -> distinct ids")

	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	// Seed an elected active store directly (no apps needed for this routing test).
	active := statestore.Component{Name: "active", Type: "state.sqlite", Metadata: map[string]string{"connectionString": filepath.Join(dir, "active.db")}}
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry([]statestore.Component{active}, nil, nil)
	rc.mu.Unlock()

	t.Run("empty id -> active (pre-warmed via pool)", func(t *testing.T) {
		_, _, _, ok := rc.ServiceFor("")
		require.True(t, ok)
	})
	t.Run("auto entry resolves by id and connects", func(t *testing.T) {
		_, _, _, ok := rc.ServiceFor(ids[autoPath])
		require.True(t, ok)
	})
	t.Run("second same-name auto entry resolves by its own id", func(t *testing.T) {
		_, _, _, ok := rc.ServiceFor(ids[autoPath2])
		require.True(t, ok)
	})
	t.Run("manual entry resolves by id and connects", func(t *testing.T) {
		_, _, _, ok := rc.ServiceFor(ids["manualstore"])
		require.True(t, ok)
	})
	t.Run("unknown id -> ok=false", func(t *testing.T) {
		_, _, _, ok := rc.ServiceFor("nosuchstoreid")
		require.False(t, ok)
	})

	require.GreaterOrEqual(t, o.opens, int32(1), "the fake opener must have been used for id lookups")
}

func TestReconciler_NoActiveNoStoresDegraded(t *testing.T) {
	home := t.TempDir()
	reg := LoadRegistry(home)
	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	// No elected store and empty name -> degraded entry, ok=true.
	_, _, _, ok := rc.ServiceFor("")
	require.True(t, ok, "empty name with no active store returns the degraded entry")
}

func TestReconciler_StoresListsAllEntriesAndMutators(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	autoPath := seedAutoComponentYAML(t, dir, "autostore", filepath.Join(dir, "auto.db"))
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "autostore", Type: "state.sqlite", Source: SourceAuto, Path: autoPath}))

	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	// Elect "autostore" active so the active flag is exercised.
	active := statestore.Component{Name: "autostore", Type: "state.sqlite", Path: autoPath,
		Metadata: map[string]string{"connectionString": filepath.Join(dir, "auto.db")}}
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry([]statestore.Component{active}, nil, nil)
	rc.mu.Unlock()

	// AddStore -> a manual entry appears in Stores().
	require.NoError(t, rc.AddStore("manualpg", "state.postgresql", map[string]string{"connectionString": "host=h dbname=d"}))

	infos := rc.Stores()
	byName := map[string]server.StoreInfo{}
	for _, i := range infos {
		byName[i.Name] = i
	}
	require.Contains(t, byName, "autostore")
	require.Contains(t, byName, "manualpg")
	require.Equal(t, "auto", byName["autostore"].Source)
	require.NotEmpty(t, byName["autostore"].ID)
	require.True(t, byName["autostore"].Active, "the elected store is flagged active")
	require.Equal(t, "manual", byName["manualpg"].Source)
	require.NotEmpty(t, byName["manualpg"].ID)
	require.False(t, byName["manualpg"].Active)
	require.Equal(t, "h/d", byName["manualpg"].Connection, "manual pg connection is secrets-free ConnInfo")

	pgID := byName["manualpg"].ID

	// UpdateStore mutates the manual entry, addressed by id, and returns the new id.
	newID, err := rc.UpdateStore(pgID, "manualpg", "state.postgresql", map[string]string{"connectionString": "host=h2 dbname=d2"})
	require.NoError(t, err)
	require.Equal(t, pgID, newID) // same name → same id
	for _, i := range rc.Stores() {
		if i.ID == pgID {
			require.Equal(t, "h2/d2", i.Connection)
		}
	}

	// DeleteStore removes it, addressed by id.
	require.NoError(t, rc.DeleteStore(pgID))
	for _, i := range rc.Stores() {
		require.NotEqual(t, pgID, i.ID)
	}
}

// staticApps is a discovery.Service double returning a fixed instance list
// (unit-tag counterpart of the integration-only wiringFakeApps).
type staticApps struct {
	instances []discovery.Instance
}

func (a staticApps) List(context.Context) ([]discovery.Instance, error) {
	return a.instances, nil
}

func (a staticApps) Get(_ context.Context, appID string) (discovery.Instance, error) {
	for _, in := range a.instances {
		if in.AppID == appID {
			return in, nil
		}
	}
	return discovery.Instance{}, discovery.ErrNotFound
}

// TestServiceFor_SidecarComposite asserts the selection rule wiring, not the
// gRPC data path (covered in pkg/workflow): with no store elected, a
// testcontainers app with a gRPC port must make ServiceFor("") return a
// service whose List does NOT fail with ErrNoStore.
func TestServiceFor_SidecarComposite(t *testing.T) {
	apps := staticApps{instances: []discovery.Instance{{
		AppID: "tc-app", InstanceKey: "crazy_lamport",
		Source: discovery.SourceTestcontainers, GRPCPort: 1, SidecarReachable: true,
	}}}
	pool := newConnPool("default", &http.Client{}, apps, failingOpener{}.open, nil)
	rc := newReconciler(context.Background(), apps, "default", "", "", &http.Client{}, nil, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	svc, _, _, ok := rc.ServiceFor("")
	require.True(t, ok)
	// The gRPC endpoint (port 1) is unreachable, so the sidecar source skips
	// the app — but the composite must swallow ErrNoStore because a sidecar
	// endpoint exists. An empty page, not an error, is the contract.
	res, err := svc.List(context.Background(), workflow.ListQuery{})
	require.NoError(t, err)
	require.Empty(t, res.Items)
}

// TestServiceFor_NoEndpointsPreservesErrNoStore keeps the existing no-store
// banner behavior when nothing is sidecar-eligible.
func TestServiceFor_NoEndpointsPreservesErrNoStore(t *testing.T) {
	apps := staticApps{instances: []discovery.Instance{{
		AppID: "plain-app", Source: discovery.SourceStandalone,
	}}}
	pool := newConnPool("default", &http.Client{}, apps, failingOpener{}.open, nil)
	rc := newReconciler(context.Background(), apps, "default", "", "", &http.Client{}, nil, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	svc, _, _, ok := rc.ServiceFor("")
	require.True(t, ok)
	_, err := svc.List(context.Background(), workflow.ListQuery{})
	require.ErrorIs(t, err, workflow.ErrNoStore)
}

// failingOpener always fails to open, simulating an unreachable backend.
type failingOpener struct{}

func (failingOpener) open(_ context.Context, _ statestore.Component) (statestore.Store, error) {
	return nil, errors.New("dial tcp: connection refused")
}

func TestReconciler_ServiceForUnreachableByID(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	autoPath := seedAutoComponentYAML(t, dir, "downstore", filepath.Join(dir, "down.db"))
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "downstore", Type: "state.sqlite", Source: SourceAuto, Path: autoPath}))

	var id string
	for _, e := range reg.List() {
		if e.Path == autoPath {
			id = e.ID
		}
	}
	require.NotEmpty(t, id)

	pool := newConnPool("default", &http.Client{}, nil, failingOpener{}.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	svc, _, _, ok := rc.ServiceFor(id)
	require.True(t, ok, "a known but unreachable store is still ok=true")
	_, err := svc.List(context.Background(), workflow.ListQuery{})
	require.True(t, errors.Is(err, workflow.ErrStoreUnreachable), "unreachable store yields ErrStoreUnreachable, not ErrNoStore")
	require.False(t, errors.Is(err, workflow.ErrNoStore))
}

func TestReconciler_ServiceForUnreachableActive(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	reg := LoadRegistry(home)
	pool := newConnPool("default", &http.Client{}, nil, failingOpener{}.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	// Elect an active store; the pool's opener will fail to connect to it.
	active := statestore.Component{Name: "activedown", Type: "state.sqlite", Metadata: map[string]string{"connectionString": filepath.Join(dir, "active.db")}}
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry([]statestore.Component{active}, nil, nil)
	rc.mu.Unlock()

	svc, _, _, ok := rc.ServiceFor("")
	require.True(t, ok)
	_, err := svc.List(context.Background(), workflow.ListQuery{})
	require.True(t, errors.Is(err, workflow.ErrStoreUnreachable), "active-but-unreachable yields ErrStoreUnreachable")
}

func TestReconciler_ServiceForNoStoreStillErrNoStore(t *testing.T) {
	home := t.TempDir()
	reg := LoadRegistry(home)
	pool := newConnPool("default", &http.Client{}, nil, failingOpener{}.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	// No elected store and empty id -> degraded/ErrNoStore (genuinely no store).
	svc, _, _, ok := rc.ServiceFor("")
	require.True(t, ok)
	_, err := svc.List(context.Background(), workflow.ListQuery{})
	require.True(t, errors.Is(err, workflow.ErrNoStore), "no store at all stays ErrNoStore")
}

func TestReconciler_ServiceForUnknownID(t *testing.T) {
	home := t.TempDir()
	reg := LoadRegistry(home)
	pool := newConnPool("default", &http.Client{}, nil, failingOpener{}.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	_, _, _, ok := rc.ServiceFor("nosuchid")
	require.False(t, ok, "unknown id -> ok=false")
}

// blockingCtxOpener blocks inside open until the passed context is cancelled,
// simulating a slow dial. started is closed when the open begins.
type blockingCtxOpener struct {
	started chan struct{}
}

func (o *blockingCtxOpener) open(ctx context.Context, _ statestore.Component) (statestore.Store, error) {
	close(o.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestReconciler_BaseCtxCancelAbortsPreWarm verifies issue 4: a reconcile
// pre-warm dial must derive its context from the reconciler's base context, so
// shutdown (Ctrl-C) aborts an in-flight open promptly instead of blocking for
// the full connectTimeout (15s).
func TestReconciler_BaseCtxCancelAbortsPreWarm(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	compPath := seedAutoComponentYAML(t, dir, "slowstore", filepath.Join(dir, "slow.db"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := &blockingCtxOpener{started: make(chan struct{})}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	reg := LoadRegistry(home)
	// stateStorePath = compPath so reconcile detects and elects it, then pre-warms.
	rc := newReconciler(ctx, nil, "default", home, compPath, &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	done := make(chan struct{})
	go func() {
		rc.reconcile(nil, "fp-prewarm")
		close(done)
	}()

	<-o.started // the pre-warm dial is in flight
	cancel()    // simulate Ctrl-C: base context cancelled

	select {
	case <-done:
		// pre-warm aborted promptly
	case <-time.After(3 * time.Second):
		t.Fatal("reconcile pre-warm did not abort after base context cancellation")
	}
}

// TestComponentFor_WarnsOnUnresolvedSecrets verifies issue 3: componentFor must
// log a warning when secretKeyRef metadata cannot be resolved, instead of
// silently discarding the unresolved keys. The diagnostic text now comes
// from pkg/secrets (via resolveComponentSecrets) rather than the old,
// now-removed statestore helper, so it names the field and the pkg/secrets
// status instead of the old "unresolved secretKeyRef metadata" wording.
func TestComponentFor_WarnsOnUnresolvedSecrets(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	y := "apiVersion: dapr.io/v1alpha1\nkind: Component\nmetadata:\n  name: secretbacked\n" +
		"spec:\n  type: state.postgresql\n  version: v1\n  metadata:\n" +
		"  - name: connectionString\n    secretKeyRef:\n      name: pgconn\n      key: pgconn\n" +
		"auth:\n  secretStore: missing-secrets\n"
	p := filepath.Join(dir, "secretbacked.yaml")
	require.NoError(t, os.WriteFile(p, []byte(y), 0o644))
	abs, err := filepath.Abs(p)
	require.NoError(t, err)

	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "secretbacked", Type: "state.postgresql", Source: SourceAuto, Path: abs}))
	var id string
	for _, e := range reg.List() {
		id = e.ID
	}
	require.NotEmpty(t, id)

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	_, ok := rc.componentFor(id)
	require.True(t, ok)
	require.Contains(t, buf.String(), "unresolved secret reference",
		"componentFor must warn when secretKeyRef metadata cannot be resolved")
	require.Contains(t, buf.String(), "connectionString unresolved",
		"the warning must name the unresolved field")
}

func TestAddStoreDuplicateNameFriendlyError(t *testing.T) {
	home := t.TempDir()
	reg := LoadRegistry(home)
	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	require.NoError(t, rc.AddStore("dup", "state.redis", map[string]string{"redisHost": "h"}))
	err := rc.AddStore("dup", "state.redis", map[string]string{"redisHost": "h"})
	require.Error(t, err)
	require.Contains(t, err.Error(), `a connection named "dup" already exists`)
	// The API maps duplicates to 409 via errors.Is, so the friendly wrap must
	// preserve the sentinel.
	require.ErrorIs(t, err, os.ErrExist,
		"AddStore duplicate error must keep os.ErrExist in the chain")
}

func TestReconciler_StoresOrderingAndDismissedFilter(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	autoPath := seedAutoComponentYAML(t, dir, "autostore", filepath.Join(dir, "auto.db"))
	reg := LoadRegistry(home)
	reg.now = tickClock(time.Date(2026, 7, 6, 12, 0, 0, 0, time.UTC))

	// Insertion order: autostore (oldest), then manual m1, m2 (newest).
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "autostore", Type: "state.sqlite", Source: SourceAuto, Path: autoPath}))
	require.NoError(t, reg.Add(ConnEntry{Name: "m1", Type: "state.postgresql", Source: SourceManual,
		Metadata: map[string]string{"connectionString": "host=h1 dbname=d1"}}))
	require.NoError(t, reg.Add(ConnEntry{Name: "m2", Type: "state.postgresql", Source: SourceManual,
		Metadata: map[string]string{"connectionString": "host=h2 dbname=d2"}}))

	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	// No active store: pure recency order, newest first.
	names := func() []string {
		var out []string
		for _, i := range rc.Stores() {
			out = append(out, i.Name)
		}
		return out
	}
	require.Equal(t, []string{"m2", "m1", "autostore"}, names(), "newest updatedAt first")
	for _, i := range rc.Stores() {
		require.False(t, i.UpdatedAt.IsZero(), "Stores must expose updatedAt")
	}

	// Elect autostore active: it is pinned first despite being oldest.
	active := statestore.Component{Name: "autostore", Type: "state.sqlite", Path: autoPath,
		Metadata: map[string]string{"connectionString": filepath.Join(dir, "auto.db")}}
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry([]statestore.Component{active}, nil, nil)
	rc.mu.Unlock()
	require.Equal(t, []string{"autostore", "m2", "m1"}, names(), "active store is pinned first")

	// A dismissed entry disappears from Stores() (but stays in the registry).
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry(nil, nil, nil)
	rc.mu.Unlock()
	autoID := rc.Stores()[2].ID
	require.NoError(t, reg.Delete(autoID))
	require.Equal(t, []string{"m2", "m1"}, names(), "dismissed entries are hidden")
	require.Len(t, reg.List(), 3, "the tombstoned entry is still persisted")
}

func TestSortStores_ZeroTimestampsLast(t *testing.T) {
	// Entries from registry files written before updatedAt existed load with a
	// zero timestamp and must sort after stamped entries.
	out := []server.StoreInfo{
		{Name: "legacy"},
		{Name: "recent", UpdatedAt: time.Date(2026, 7, 6, 12, 0, 0, 0, time.UTC)},
	}
	sortStores(out)
	require.Equal(t, "recent", out[0].Name)
	require.Equal(t, "legacy", out[1].Name)
}

func TestReconciler_DeleteStoreRefusesActive(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	autoPath := seedAutoComponentYAML(t, dir, "autostore", filepath.Join(dir, "auto.db"))
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "autostore", Type: "state.sqlite", Source: SourceAuto, Path: autoPath}))

	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	active := statestore.Component{Name: "autostore", Type: "state.sqlite", Path: autoPath,
		Metadata: map[string]string{"connectionString": filepath.Join(dir, "auto.db")}}
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry([]statestore.Component{active}, nil, nil)
	rc.mu.Unlock()

	id := rc.Stores()[0].ID
	err := rc.DeleteStore(id)
	require.ErrorIs(t, err, server.ErrActiveStore, "deleting the active store must be refused")
	require.False(t, reg.List()[0].Dismissed, "the entry must be untouched")

	// Once no longer active, the same delete succeeds (tombstones the entry).
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry(nil, nil, nil)
	rc.mu.Unlock()
	require.NoError(t, rc.DeleteStore(id))
	require.True(t, reg.List()[0].Dismissed)
}

func TestReconcilerTranslatesComposeStore(t *testing.T) {
	dir := t.TempDir()
	yaml := `apiVersion: dapr.io/v1alpha1
kind: Component
metadata:
  name: statestore
spec:
  type: state.redis
  version: v1
  metadata:
  - name: redisHost
    value: redis:6379`
	if err := os.WriteFile(filepath.Join(dir, "statestore.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	composeEnv := func() discovery.ComposeEnv {
		return discovery.ComposeEnv{
			Projects: map[string]discovery.ComposeProject{
				"saga": {},
			},
			PathProject: map[string]string{dir: "saga"},
			Addrs: addrmap.NewTable([]addrmap.Container{
				{ID: "r1", Name: "saga-redis-1", Group: "saga", Service: "redis", Ports: map[int]int{6379: 16379}},
			}),
		}
	}
	rc := newReconciler(context.Background(), nil, "default", "", "", nil, nil, nil, composeEnv, nil, nil, nil)
	c := statestore.Component{
		Name: "statestore", Type: "state.redis", Path: filepath.Join(dir, "statestore.yaml"),
		Metadata: map[string]string{"redisHost": "redis:6379"},
	}
	got := rc.translate(c)
	if got.Metadata["redisHost"] != "localhost:16379" {
		t.Fatalf("redisHost: %q", got.Metadata["redisHost"])
	}
	// A store outside any compose project is untouched.
	foreign := statestore.Component{Name: "s", Type: "state.redis",
		Path: "/elsewhere/s.yaml", Metadata: map[string]string{"redisHost": "redis:6379"}}
	if rc.translate(foreign).Metadata["redisHost"] != "redis:6379" {
		t.Fatal("foreign store must be untouched")
	}
}

func TestTranslateDocsLayoutStore(t *testing.T) {
	dir := t.TempDir()
	composeEnv := func() discovery.ComposeEnv {
		return discovery.ComposeEnv{
			Projects:    map[string]discovery.ComposeProject{"shop": {}},
			PathProject: map[string]string{dir: "shop"},
			Addrs: addrmap.NewTable([]addrmap.Container{
				{ID: "d1", Name: "shop-daprd-1", Group: "shop", Service: "daprd", NetworkMode: "container:app1"},
				{ID: "r1", Name: "shop-redis-1", Group: "shop", Service: "redis", Ports: map[int]int{6379: 55013}},
			}),
		}
	}
	rc := newReconciler(context.Background(), nil, "default", "", "", nil, nil, nil, composeEnv, nil, nil, nil)
	c := statestore.Component{
		Name: "statestore", Type: "state.redis", Path: filepath.Join(dir, "statestore.yaml"),
		Metadata: map[string]string{"redisHost": "redis:6379"},
	}
	require.Equal(t, "localhost:55013", rc.translate(c).Metadata["redisHost"])
}

func TestReconciler_UndismissActiveStore(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	autoPath := seedAutoComponentYAML(t, dir, "autostore", filepath.Join(dir, "auto.db"))
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "autostore", Type: "state.sqlite", Source: SourceAuto, Path: autoPath}))

	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	// Tombstone it, then simulate reconcile electing it active.
	require.NoError(t, rc.DeleteStore(reg.List()[0].ID))
	require.Empty(t, rc.Stores(), "dismissed store is hidden")

	rc.undismissActive(&statestore.Component{Name: "autostore", Type: "state.sqlite", Path: autoPath})
	infos := rc.Stores()
	require.Len(t, infos, 1, "the active store must reappear")
	require.Equal(t, "autostore", infos[0].Name)

	// nil / pathless components are safe no-ops.
	rc.undismissActive(nil)
	rc.undismissActive(&statestore.Component{Name: "manual-ish"})
}

// A store provided by a RUNNING app must be un-dismissed on reconcile even
// when it is not the one elected active — otherwise a store a live app is
// using stays hidden forever (undismissActive only rescues the elected store).
func TestReconciler_UndismissAppProvidedRunningStore(t *testing.T) {
	home := t.TempDir()
	dirA := t.TempDir()
	dirB := t.TempDir()

	pathA := seedAutoComponentYAML(t, dirA, "storea", filepath.Join(dirA, "a.db"))
	pathB := seedAutoComponentYAML(t, dirB, "storeb", filepath.Join(dirB, "b.db"))

	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "storea", Type: "state.sqlite", Source: SourceAuto, Path: pathA}))
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "storeb", Type: "state.sqlite", Source: SourceAuto, Path: pathB}))

	dismissed := func(path string) bool {
		for _, e := range reg.List() {
			if e.Path == path {
				return e.Dismissed
			}
		}
		return false
	}
	var idB string
	for _, e := range reg.List() {
		if e.Path == pathB {
			idB = e.ID
		}
	}
	require.NoError(t, reg.Delete(idB)) // user dismissed store B earlier
	require.True(t, dismissed(pathB))

	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	// Two RUNNING apps, each providing its own store. App A's store wins
	// election (first in scan order); app B's is provided but not active.
	apps := []discovery.Instance{
		{AppID: "a", DaprdStatus: "running", ResourcePaths: []string{dirA},
			Components: []discovery.Component{{Name: "storea", Type: "state.sqlite"}}},
		{AppID: "b", DaprdStatus: "running", ResourcePaths: []string{dirB},
			Components: []discovery.Component{{Name: "storeb", Type: "state.sqlite"}}},
	}
	rc.reconcile(apps, "fp1")

	require.False(t, dismissed(pathB), "a store provided by a running app must be un-dismissed even when not active")
	var names []string
	for _, i := range rc.Stores() {
		names = append(names, i.Name)
	}
	require.Contains(t, names, "storeb", "the un-dismissed store must reappear in the panel")
}
