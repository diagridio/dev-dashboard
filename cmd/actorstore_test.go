//go:build unit

package cmd

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/diagridio/dev-dashboard/pkg/addrmap"
	"github.com/diagridio/dev-dashboard/pkg/discovery"
	"github.com/diagridio/dev-dashboard/pkg/statestore"
	"github.com/stretchr/testify/require"
)

func newActorStoreRC(t *testing.T, reg *ConnRegistry) *reconciler {
	t.Helper()
	o := &fakeOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", t.TempDir(), "", &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })
	return rc
}

func stateComps(names ...string) []discovery.Component {
	out := []discovery.Component{}
	for _, n := range names {
		out = append(out, discovery.Component{Name: n, Type: "state.redis"})
	}
	return out
}

func manualID(t *testing.T, reg *ConnRegistry, name string) string {
	t.Helper()
	for _, e := range reg.List() {
		if e.Source == SourceManual && e.Name == name {
			return e.ID
		}
	}
	t.Fatalf("no manual entry %s", name)
	return ""
}

func TestActorStoreForPicksActorStore(t *testing.T) {
	reg := LoadRegistry(t.TempDir())
	require.NoError(t, reg.Add(ConnEntry{Name: "statestore", Type: "state.redis", Metadata: map[string]string{"actorStateStore": "true"}}))
	require.NoError(t, reg.Add(ConnEntry{Name: "cache", Type: "state.redis"}))
	rc := newActorStoreRC(t, reg)

	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("statestore", "cache")})
	require.True(t, ref.OK)
	require.Equal(t, "statestore", ref.Name)
	require.Equal(t, manualID(t, reg, "statestore"), ref.ID)
	_, found := rc.StateFor(ref.ID)
	require.True(t, found)
}

func TestActorStoreForPathAware(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "app", "resources")
	otherDir := filepath.Join(dir, "global")
	mine := seedActorYAML(t, appDir, "statestore")
	other := seedActorYAML(t, otherDir, "statestore")
	reg := LoadRegistry(t.TempDir())
	// Other is registered first so a naive first-match would pick it.
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: other}))
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: mine}))
	rc := newActorStoreRC(t, reg)

	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("statestore"), ResourcePaths: []string{appDir}})
	require.True(t, ref.OK)
	require.Equal(t, "statestore", ref.Name)
	require.Equal(t, entryID(SourceAuto, normPath(mine)), ref.ID)
}

// seedActorYAML writes a sqlite component flagged as the actor state store.
func seedActorYAML(t *testing.T, dir, name string) string {
	t.Helper()
	return seedFlaggedYAML(t, dir, name, "\"true\"")
}

// seedFlaggedYAML writes a sqlite component whose actorStateStore value is flag
// (a YAML scalar, quoted or not).
func seedFlaggedYAML(t *testing.T, dir, name, flag string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	y := "apiVersion: dapr.io/v1alpha1\nkind: Component\nmetadata:\n  name: " + name +
		"\nspec:\n  type: state.sqlite\n  version: v1\n  metadata:\n  - name: connectionString\n    value: " +
		filepath.Join(dir, "x.db") + "\n  - name: actorStateStore\n    value: " + flag + "\n"
	p, err := filepath.Abs(filepath.Join(dir, name+".yaml"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p, []byte(y), 0o644))
	return p
}

func TestActorStoreForNotConnected(t *testing.T) {
	rc := newActorStoreRC(t, LoadRegistry(t.TempDir()))
	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("statestore")})
	require.False(t, ref.OK)
	require.Empty(t, ref.ID)
	require.Equal(t, "statestore", ref.Name)
	require.Empty(t, ref.Hint, "the existing 'isn't connected' text covers this case")

	ref = rc.ActorStoreFor(discovery.Instance{})
	require.False(t, ref.OK)
	require.Empty(t, ref.ID)
	require.Empty(t, ref.Name)
	require.Empty(t, ref.Hint)
}

func TestActorStoreForContainerPosture(t *testing.T) {
	dir := t.TempDir()
	rc := newActorStoreRC(t, nil)
	active := statestore.Component{Name: "wfstore", Type: "state.sqlite", Path: filepath.Join(dir, "statestore.yaml"),
		Metadata: map[string]string{"actorStateStore": "true"}}
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry([]statestore.Component{active}, nil, nil)
	rc.mu.Unlock()

	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("wfstore")})
	require.True(t, ref.OK)
	require.Equal(t, "wfstore", ref.Name)
	require.Equal(t, entryID(SourceAuto, normPath(active.Path)), ref.ID)

	ref = rc.ActorStoreFor(discovery.Instance{Components: stateComps("other")})
	require.False(t, ref.OK)
	require.Empty(t, ref.ID)
	require.Equal(t, "other", ref.Name)

	// The elected store is only the actor store when it is flagged as one.
	unflagged := statestore.Component{Name: "wfstore", Type: "state.sqlite", Path: filepath.Join(dir, "statestore.yaml")}
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry([]statestore.Component{unflagged}, nil, nil)
	rc.mu.Unlock()
	ref = rc.ActorStoreFor(discovery.Instance{Components: stateComps("a", "wfstore")})
	require.False(t, ref.OK)
	require.Empty(t, ref.ID)
	require.Equal(t, "wfstore", ref.Name)
}

func TestActorStoreForNoneFlagged(t *testing.T) {
	reg := LoadRegistry(t.TempDir())
	require.NoError(t, reg.Add(ConnEntry{Name: "b", Type: "state.redis"}))
	require.NoError(t, reg.Add(ConnEntry{Name: "a", Type: "state.redis"}))
	rc := newActorStoreRC(t, reg)

	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("a", "b")})
	require.False(t, ref.OK)
	require.Empty(t, ref.ID)
	require.Equal(t, "a", ref.Name)

	// A single registered but unflagged store is not an actor store either.
	ref = rc.ActorStoreFor(discovery.Instance{Components: stateComps("a")})
	require.False(t, ref.OK)
	require.Equal(t, "a", ref.Name)
}

// TestActorStoreOwnBeatsSameNamed: a statestore in ~/.dapr/components and one
// under the app's resource path share a name; the app's own one wins, whatever
// the registry order.
func TestActorStoreOwnBeatsSameNamed(t *testing.T) {
	home := t.TempDir()
	appDir := filepath.Join(t.TempDir(), "resources")
	global := seedActorYAML(t, filepath.Join(home, ".dapr", "components"), "statestore")
	mine := seedActorYAML(t, appDir, "statestore")
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: global}))
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: mine}))
	rc := newActorStoreRC(t, reg)

	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("statestore"), ResourcePaths: []string{appDir}})
	require.True(t, ref.OK)
	require.Equal(t, "statestore", ref.Name)
	require.Equal(t, entryID(SourceAuto, normPath(mine)), ref.ID)
	require.Empty(t, ref.Hint)
}

// TestActorStoreDaprRunDefaultIsOwn: a plain `dapr run` app reports no
// ResourcePaths (the Dapr CLI leaves daprd's default out) but the standalone
// scanner reads daprd's default ~/.dapr/components into DaprdResourcePaths,
// so the statestore there is its own and is used. A same-named statestore
// elsewhere isn't.
func TestActorStoreDaprRunDefaultIsOwn(t *testing.T) {
	home := t.TempDir()
	defaults := filepath.Join(home, ".dapr", "components")
	global := seedActorYAML(t, defaults, "statestore")
	other := seedActorYAML(t, filepath.Join(t.TempDir(), "resources"), "statestore")
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: other}))
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: global}))
	rc := newActorStoreRC(t, reg)

	ref := rc.ActorStoreFor(discovery.Instance{
		Source:             discovery.SourceStandalone,
		Components:         stateComps("statestore"),
		DaprdResourcePaths: []string{defaults},
	})
	require.True(t, ref.OK, ref.Hint)
	require.Equal(t, "statestore", ref.Name)
	require.Equal(t, entryID(SourceAuto, normPath(global)), ref.ID)
	require.Empty(t, ref.Hint)
}

// TestActorStoreCLIPathsBeatDaprdPaths: when the CLI reports resource paths,
// they decide what is own; DaprdResourcePaths is ignored.
func TestActorStoreCLIPathsBeatDaprdPaths(t *testing.T) {
	home := t.TempDir()
	defaults := filepath.Join(home, ".dapr", "components")
	appDir := filepath.Join(t.TempDir(), "resources")
	global := seedActorYAML(t, defaults, "statestore")
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: global}))
	rc := newActorStoreRC(t, reg)

	ref := rc.ActorStoreFor(discovery.Instance{
		Components:         stateComps("statestore"),
		ResourcePaths:      []string{appDir},
		DaprdResourcePaths: []string{defaults},
	})
	require.False(t, ref.OK)
	require.Contains(t, ref.Hint, appDir)
	require.NotContains(t, ref.Hint, "the app's resource paths: "+defaults)
}

// TestActorStoreNotOwnHintNamesDaprdPaths: for a plain `dapr run` app whose
// daprd loads a path with no flagged statestore, the hint says where the
// dashboard looked (daprd's paths), not "no resource paths".
func TestActorStoreNotOwnHintNamesDaprdPaths(t *testing.T) {
	home := t.TempDir()
	daprdDir := filepath.Join(t.TempDir(), "daprd-components")
	other := seedActorYAML(t, filepath.Join(t.TempDir(), "elsewhere"), "statestore")
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: other}))
	rc := newActorStoreRC(t, reg)

	ref := rc.ActorStoreFor(discovery.Instance{
		Source:             discovery.SourceStandalone,
		Components:         stateComps("statestore"),
		DaprdResourcePaths: []string{daprdDir},
	})
	require.False(t, ref.OK)
	require.Contains(t, ref.Hint, daprdDir)
	require.NotContains(t, ref.Hint, "reports no resource paths")
}

// TestDaprdPathsDoNotChangeElection: a plain `dapr run` app (CLI reports no
// ResourcePaths; daprd loads ~/.dapr/components) runs next to an app with its
// own --resources-path. Both load a flagged "statestore". The workflow store
// election must still pick the other app's own store, as it did before
// DaprdResourcePaths existed, while actor matching gives the plain app the
// ~/.dapr/components store as its own.
func TestDaprdPathsDoNotChangeElection(t *testing.T) {
	home := t.TempDir()
	defaults := filepath.Join(home, ".dapr", "components")
	appDir := filepath.Join(t.TempDir(), "res")
	global := seedActorYAML(t, defaults, "statestore")
	mine := seedActorYAML(t, appDir, "statestore")

	plain := discovery.Instance{
		AppID: "plain", Source: discovery.SourceStandalone,
		Components:         stateComps("statestore"),
		DaprdResourcePaths: []string{defaults},
	}
	withRes := discovery.Instance{
		AppID: "withres", Source: discovery.SourceStandalone,
		Components:    stateComps("statestore"),
		ResourcePaths: []string{appDir},
	}

	_, scanPaths, loaded, appPaths := derivePaths([]discovery.Instance{plain, withRes}, home, "", nil)
	require.NotContains(t, appPaths, defaults, "daprd-derived paths must not feed the election")
	comps, err := statestore.Detect(scanPaths)
	require.NoError(t, err)
	active := newStoreRegistry(comps, loaded, appPaths).active()
	require.NotNil(t, active)
	require.Equal(t, normPath(mine), normPath(active.Path), "workflow store must stay the other app's own store")

	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: global}))
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: mine}))
	rc := newActorStoreRC(t, reg)
	ref := rc.ActorStoreFor(plain)
	require.True(t, ref.OK, ref.Hint)
	require.Equal(t, entryID(SourceAuto, normPath(global)), ref.ID)
	ref = rc.ActorStoreFor(withRes)
	require.True(t, ref.OK, ref.Hint)
	require.Equal(t, entryID(SourceAuto, normPath(mine)), ref.ID)
}

// TestActorStoreNotOwnIsNotUsed: the only statestore candidate sits outside the
// app's resource paths, so it isn't used and the hint says what to do.
func TestActorStoreNotOwnIsNotUsed(t *testing.T) {
	home := t.TempDir()
	appDir := filepath.Join(t.TempDir(), "resources")
	global := seedActorYAML(t, filepath.Join(home, ".dapr", "components"), "statestore")
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: global}))
	rc := newActorStoreRC(t, reg)

	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("statestore"), ResourcePaths: []string{appDir}})
	require.False(t, ref.OK)
	require.Empty(t, ref.ID)
	require.Equal(t, "statestore", ref.Name)
	require.Contains(t, ref.Hint, "statestore")
	require.Contains(t, ref.Hint, appDir)
	require.Contains(t, ref.Hint, "DEVDASHBOARD_STATESTORE_FILE")
}

// TestActorStoreExplicitStateStoreFileStillWins: the hint tells the user to
// point DEVDASHBOARD_STATESTORE_FILE at the store, so a store from that file
// must be used even when it sits outside the app's resource paths.
func TestActorStoreExplicitStateStoreFileStillWins(t *testing.T) {
	home := t.TempDir()
	appDir := filepath.Join(t.TempDir(), "resources")
	file := seedActorYAML(t, filepath.Join(t.TempDir(), "elsewhere"), "statestore")
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: file}))
	pool := newConnPool("default", &http.Client{}, nil, (&fakeOpener{}).open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, file, &http.Client{}, reg, pool, nil, nil, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("statestore"), ResourcePaths: []string{appDir}})
	require.True(t, ref.OK, ref.Hint)
	require.Equal(t, entryID(SourceAuto, normPath(file)), ref.ID)
}

func TestActorStoreFlagCaseInsensitive(t *testing.T) {
	for _, flag := range []string{"True", "TRUE", "\"True\"", "\"TRUE\""} {
		t.Run(flag, func(t *testing.T) {
			appDir := filepath.Join(t.TempDir(), "resources")
			mine := seedFlaggedYAML(t, appDir, "statestore", flag)
			reg := LoadRegistry(t.TempDir())
			require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: mine}))
			rc := newActorStoreRC(t, reg)

			ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("statestore"), ResourcePaths: []string{appDir}})
			require.True(t, ref.OK, "flag %s", flag)
			require.Equal(t, entryID(SourceAuto, normPath(mine)), ref.ID)
		})
	}

	// Container posture branch: the elected store's flag is case-insensitive too.
	rc := newActorStoreRC(t, nil)
	active := statestore.Component{Name: "wfstore", Type: "state.sqlite", Path: filepath.Join(t.TempDir(), "s.yaml"),
		Metadata: map[string]string{"actorStateStore": "TRUE"}}
	rc.mu.Lock()
	rc.electedReg = newStoreRegistry([]statestore.Component{active}, nil, nil)
	rc.mu.Unlock()
	require.True(t, rc.ActorStoreFor(discovery.Instance{Components: stateComps("wfstore")}).OK)
}

// recordingOpener records every component the pool opens.
type recordingOpener struct {
	mu     sync.Mutex
	opened []statestore.Component
}

func (o *recordingOpener) open(_ context.Context, c statestore.Component) (statestore.Store, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.opened = append(o.opened, c)
	return countingStore{closes: new(atomic.Int32)}, nil
}

const tcStatestoreYAML = `apiVersion: dapr.io/v1alpha1
kind: Component
metadata:
  name: statestore
spec:
  type: state.redis
  version: v1
  metadata:
  - name: redisHost
    value: redis:6379
  - name: actorStateStore
    value: "true"
`

func tcFixture() (func() discovery.TestcontainersEnv, func() []discovery.ExtractedFile) {
	env := func() discovery.TestcontainersEnv {
		return discovery.TestcontainersEnv{
			Addrs: addrmap.NewTable([]addrmap.Container{
				{ID: "d1", Name: "tc-daprd", Group: "sess-1", Aliases: []string{"daprd"}},
				{ID: "r1", Name: "tc-redis", Group: "sess-1", Aliases: []string{"redis"}, Ports: map[int]int{6379: 32768}},
			}),
			ContainerSession: map[string]string{"tc-daprd": "sess-1", "tc-redis": "sess-1"},
		}
	}
	files := func() []discovery.ExtractedFile {
		return []discovery.ExtractedFile{{Container: "tc-daprd", Path: "/dapr-resources/statestore.yaml", Content: []byte(tcStatestoreYAML)}}
	}
	return env, files
}

func TestActorStoreTestcontainersOwn(t *testing.T) {
	home := t.TempDir()
	// The `dapr init` statestore, flagged as the actor store, sits in the registry.
	global := seedActorYAML(t, filepath.Join(home, ".dapr", "components"), "statestore")
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: global}))

	tcEnv, tcFiles := tcFixture()
	o := &recordingOpener{}
	pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, nil, tcEnv, tcFiles)
	t.Cleanup(func() { _ = rc.Close() })

	in := discovery.Instance{
		Source:        discovery.SourceTestcontainers,
		Components:    stateComps("statestore"),
		ResourcePaths: []string{"tc-daprd:/dapr-resources"},
	}
	ref := rc.ActorStoreFor(in)
	require.True(t, ref.OK, ref.Hint)
	require.Equal(t, "statestore", ref.Name)
	require.True(t, strings.HasPrefix(ref.ID, tcSource), "id %q must carry the tc source", ref.ID)
	require.NotEqual(t, entryID(SourceAuto, normPath(global)), ref.ID, "the dapr init statestore must not be picked")

	_, found := rc.StateFor(ref.ID)
	require.True(t, found)
	require.Len(t, o.opened, 1)
	require.Equal(t, "localhost:32768", o.opened[0].Metadata["redisHost"])

	// An extracted file from another container isn't this app's own, and the
	// dapr init statestore isn't used in its place.
	other := in
	other.ResourcePaths = []string{"other-daprd:/dapr-resources"}
	ref = rc.ActorStoreFor(other)
	require.False(t, ref.OK)
	require.Empty(t, ref.ID)
	require.Contains(t, ref.Hint, "other-daprd:/dapr-resources")
}

// TestActorStoreTestcontainersUnpublished: the app's own extracted store
// points at a container port that isn't published, so the ref carries a hint
// naming the port and container instead of dialling the in-network name.
func TestActorStoreTestcontainersUnpublished(t *testing.T) {
	_, tcFiles := tcFixture()
	tcEnv := func() discovery.TestcontainersEnv {
		return discovery.TestcontainersEnv{
			Addrs: addrmap.NewTable([]addrmap.Container{
				{ID: "d1", Name: "tc-daprd", Group: "sess-1", Aliases: []string{"daprd"}},
				{ID: "r1", Name: "tc-redis", Group: "sess-1", Aliases: []string{"redis"}},
			}),
			ContainerSession: map[string]string{"tc-daprd": "sess-1", "tc-redis": "sess-1"},
		}
	}
	in := discovery.Instance{
		Source:        discovery.SourceTestcontainers,
		Components:    stateComps("statestore"),
		ResourcePaths: []string{"tc-daprd:/dapr-resources"},
	}
	for name, reg := range map[string]*ConnRegistry{"host": LoadRegistry(t.TempDir()), "container posture": nil} {
		o := &recordingOpener{}
		pool := newConnPool("default", &http.Client{}, nil, o.open, nil)
		rc := newReconciler(context.Background(), nil, "default", t.TempDir(), "", &http.Client{}, reg, pool, nil, nil, tcEnv, tcFiles)
		t.Cleanup(func() { _ = rc.Close() })

		ref := rc.ActorStoreFor(in)
		require.False(t, ref.OK, name)
		require.Empty(t, ref.ID, name)
		require.Equal(t, "statestore", ref.Name, name)
		require.Contains(t, ref.Hint, "port 6379 of tc-redis isn't published", name)
		require.Empty(t, o.opened, name)
	}
}

func TestActorStoreContainerPostureResourcesPath(t *testing.T) {
	resDir := t.TempDir()
	comp := seedActorYAML(t, resDir, "statestore")
	pool := newConnPool("default", &http.Client{}, nil, (&fakeOpener{}).open, nil)
	rc := newReconciler(context.Background(), nil, "default", "", "", &http.Client{}, nil, pool, nil, []string{resDir}, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("statestore")})
	require.True(t, ref.OK, ref.Hint)
	require.Equal(t, "statestore", ref.Name)
	require.Equal(t, entryID(SourceAuto, normPath(comp)), ref.ID)
	_, found := rc.StateFor(ref.ID)
	require.True(t, found, "StateFor must accept the resources-path store id")

	ref = rc.ActorStoreFor(discovery.Instance{Components: stateComps("orders")})
	require.False(t, ref.OK)
	require.Equal(t, "orders", ref.Name)
	require.Contains(t, ref.Hint, "orders")
	require.Contains(t, ref.Hint, "DEVDASHBOARD_STATESTORE_FILE")
	require.Contains(t, ref.Hint, "DEVDASHBOARD_RESOURCES_PATH")

	// Reconcile with no apps: the actor-store match didn't add the
	// resources-path store to the election or the store list.
	rc.reconcile(nil, "fp")
	for _, s := range rc.Stores() {
		require.NotEqual(t, comp, s.Path, "the matched store must not be listed")
	}
	if active := rc.activeComponent(); active != nil {
		require.NotEqual(t, comp, active.Path, "the matched store must not be elected")
	}
}

// TestActorStoreExplicitBeatsTestcontainers: a manual connection, or the
// --statestore / DEVDASHBOARD_STATESTORE_FILE component, beats the store
// extracted from the app's Testcontainers daprd container.
func TestActorStoreExplicitBeatsTestcontainers(t *testing.T) {
	in := discovery.Instance{
		Source:        discovery.SourceTestcontainers,
		Components:    stateComps("statestore"),
		ResourcePaths: []string{"tc-daprd:/dapr-resources"},
	}
	tcEnv, tcFiles := tcFixture()
	newRC := func(t *testing.T, home, stateFile string, reg *ConnRegistry) *reconciler {
		pool := newConnPool("default", &http.Client{}, nil, (&fakeOpener{}).open, nil)
		rc := newReconciler(context.Background(), nil, "default", home, stateFile, &http.Client{}, reg, pool, nil, nil, tcEnv, tcFiles)
		t.Cleanup(func() { _ = rc.Close() })
		return rc
	}

	t.Run("manual connection", func(t *testing.T) {
		reg := LoadRegistry(t.TempDir())
		require.NoError(t, reg.Add(ConnEntry{Name: "statestore", Type: "state.redis", Metadata: map[string]string{"actorStateStore": "true"}}))
		ref := newRC(t, t.TempDir(), "", reg).ActorStoreFor(in)
		require.True(t, ref.OK, ref.Hint)
		require.Equal(t, manualID(t, reg, "statestore"), ref.ID)
		require.False(t, strings.HasPrefix(ref.ID, tcSource+"-"))
	})

	t.Run("statestore file", func(t *testing.T) {
		file := seedActorYAML(t, filepath.Join(t.TempDir(), "elsewhere"), "statestore")
		reg := LoadRegistry(t.TempDir())
		require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: file}))
		ref := newRC(t, t.TempDir(), file, reg).ActorStoreFor(in)
		require.True(t, ref.OK, ref.Hint)
		require.Equal(t, entryID(SourceAuto, normPath(file)), ref.ID)
	})
}

// TestActorStoreHostResourcesPathIsExplicit: in host mode a component under
// DEVDASHBOARD_RESOURCES_PATH is an explicit choice, ranked with --statestore:
// it beats a same-named store outside the app, and the app's own still wins.
func TestActorStoreHostResourcesPathIsExplicit(t *testing.T) {
	home := t.TempDir()
	resDir := filepath.Join(t.TempDir(), "mounted")
	global := seedActorYAML(t, filepath.Join(home, ".dapr", "components"), "statestore")
	chosen := seedActorYAML(t, resDir, "statestore")
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: global}))
	pool := newConnPool("default", &http.Client{}, nil, (&fakeOpener{}).open, nil)
	rc := newReconciler(context.Background(), nil, "default", home, "", &http.Client{}, reg, pool, nil, []string{resDir}, nil, nil)
	t.Cleanup(func() { _ = rc.Close() })

	in := discovery.Instance{Components: stateComps("statestore"), ResourcePaths: []string{filepath.Join(t.TempDir(), "app")}}
	ref := rc.ActorStoreFor(in)
	require.True(t, ref.OK, ref.Hint)
	require.Equal(t, entryID(SourceAuto, normPath(chosen)), ref.ID)
	_, found := rc.StateFor(ref.ID)
	require.True(t, found, "StateFor must accept the resources-path store id in host mode")

	// The app's own flagged store still wins over the resources path.
	appDir := filepath.Join(t.TempDir(), "own")
	mine := seedActorYAML(t, appDir, "statestore")
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: mine}))
	in.ResourcePaths = []string{appDir}
	ref = rc.ActorStoreFor(in)
	require.True(t, ref.OK, ref.Hint)
	require.Equal(t, entryID(SourceAuto, normPath(mine)), ref.ID)
}

// TestActorStoreNotOwnHintWhenOwnUnflagged: the hint is accurate when the app's
// own same-named store exists but isn't flagged actorStateStore.
func TestActorStoreNotOwnHintWhenOwnUnflagged(t *testing.T) {
	home := t.TempDir()
	appDir := filepath.Join(t.TempDir(), "resources")
	global := seedActorYAML(t, filepath.Join(home, ".dapr", "components"), "statestore")
	mine := seedFlaggedYAML(t, appDir, "statestore", "\"false\"")
	reg := LoadRegistry(home)
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: global}))
	require.NoError(t, reg.UpsertAuto(ConnEntry{Name: "statestore", Type: "state.sqlite", Path: mine}))
	rc := newActorStoreRC(t, reg)

	ref := rc.ActorStoreFor(discovery.Instance{Components: stateComps("statestore"), ResourcePaths: []string{appDir}})
	require.False(t, ref.OK)
	require.Contains(t, ref.Hint, global)
	require.NotContains(t, ref.Hint, "the only")
	require.Contains(t, ref.Hint, "flagged actorStateStore")
}
