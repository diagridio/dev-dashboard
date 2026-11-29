//go:build unit

package discovery

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeCRT struct {
	responses map[string][]byte // key: first two args joined by space
	errs      map[string]error
	calls     []string
}

func (f *fakeCRT) key(args []string) string {
	if len(args) >= 2 {
		return args[0] + " " + args[1]
	}
	return strings.Join(args, " ")
}

func (f *fakeCRT) Run(_ context.Context, args ...string) ([]byte, error) {
	k := f.key(args)
	f.calls = append(f.calls, k)
	if err, ok := f.errs[k]; ok {
		return nil, err
	}
	return f.responses[k], nil
}

func (f *fakeCRT) Stream(context.Context, ...string) (<-chan string, error) {
	return nil, errors.New("not used")
}

func newFakeCRT(t *testing.T) *fakeCRT {
	t.Helper()
	inspect, err := os.ReadFile("testdata/compose_inspect.json")
	if err != nil {
		t.Fatal(err)
	}
	return &fakeCRT{responses: map[string][]byte{
		"ps -aq":         []byte("aaa111\nbbb222\nccc333\n"),
		"inspect aaa111": inspect,
	}}
}

func TestComposeSourceScan(t *testing.T) {
	crt := newFakeCRT(t)
	src := NewComposeSource(crt)
	results, err := src.Scanner()()
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("want 1 sidecar, got %d: %+v", len(results), results)
	}
	r := results[0]
	if r.AppID != "primes-go" || r.Source != SourceCompose {
		t.Fatalf("identity: %+v", r)
	}
	if r.HTTPPort != 3500 {
		t.Fatalf("host http port: %+v", r)
	}
	if r.GRPCPort != 0 {
		t.Fatalf("unpublished grpc port must be 0: %+v", r)
	}
	if !r.SidecarReachable {
		t.Fatalf("published http port => reachable: %+v", r)
	}
	if r.ComposeProject != "saga" || r.ComposeService != "primes-go-dapr" {
		t.Fatalf("compose labels: %+v", r)
	}
	if r.DaprdContainerID != "aaa111" || r.AppContainerID != "bbb222" || r.AppContainerName != "saga-primes-go-1" {
		t.Fatalf("container pairing: %+v", r)
	}
	if r.AppImage != "saga-primes-go" {
		t.Fatalf("app image: %+v", r)
	}
	// App runtime: fixture app container has entrypoint /app/server (no
	// command signal), image saga-primes-go (no image signal), and
	// GOLANG_VERSION in env — the env marker resolves it.
	if r.AppRuntime != "go" {
		t.Fatalf("app runtime from env marker: %+v", r)
	}
	if len(r.ResourcePaths) != 1 || r.ResourcePaths[0] != "/Users/dev/saga/components" {
		t.Fatalf("host resource path: %+v", r.ResourcePaths)
	}
	if r.ConfigPath != "/Users/dev/saga/dapr_config/config.yml" {
		t.Fatalf("host config path: %q", r.ConfigPath)
	}

	env := src.Env()
	if got, err := env.Addrs.Resolve("saga", "postgres-db:5432"); err != nil || got != "localhost:5432" {
		t.Fatalf("endpoint map: %q %v", got, err)
	}
	if proj, ok := env.ProjectForPath("/Users/dev/saga/components/statestore.yaml"); !ok || proj != "saga" {
		t.Fatalf("ProjectForPath: %q %v", proj, ok)
	}
	if _, ok := env.ProjectForPath("/somewhere/else.yaml"); ok {
		t.Fatal("foreign path must not match")
	}
}

func TestComposeSourceNilRunner(t *testing.T) {
	src := NewComposeSource(nil)
	results, err := src.Scanner()()
	if err != nil || results != nil {
		t.Fatalf("nil runner must be a silent no-op, got %v %v", results, err)
	}
}

func TestComposeSourceNoContainers(t *testing.T) {
	crt := &fakeCRT{responses: map[string][]byte{"ps -aq": []byte("")}}
	src := NewComposeSource(crt)
	results, err := src.Scanner()()
	if err != nil || len(results) != 0 {
		t.Fatalf("empty ps => no results, got %v %v", results, err)
	}
}

func TestComposeSourceCachesResults(t *testing.T) {
	crt := newFakeCRT(t)
	src := NewComposeSource(crt)
	now := time.Now()
	src.clock = func() time.Time { return now }
	if _, err := src.Scanner()(); err != nil {
		t.Fatal(err)
	}
	callsAfterFirst := len(crt.calls)
	if _, err := src.Scanner()(); err != nil {
		t.Fatal(err)
	}
	if len(crt.calls) != callsAfterFirst {
		t.Fatalf("second scan within TTL must hit the cache: %v", crt.calls)
	}
	now = now.Add(3 * time.Second)
	if _, err := src.Scanner()(); err != nil {
		t.Fatal(err)
	}
	if len(crt.calls) == callsAfterFirst {
		t.Fatal("scan after TTL must re-exec")
	}
}

func TestComposeSourceErrorPropagates(t *testing.T) {
	crt := &fakeCRT{errs: map[string]error{"ps -aq": errors.New("daemon down")}}
	src := NewComposeSource(crt)
	if _, err := src.Scanner()(); err == nil {
		t.Fatal("ps failure must surface as an error (Merge handles it)")
	}
}

// fakeRunnerWithStoppedApp returns a fake runner for a project with a running
// daprd sidecar paired with a stopped ("exited") app container.
func fakeRunnerWithStoppedApp(t *testing.T) *fakeCRT {
	t.Helper()
	inspect := []byte(`[
  {
    "Id": "id1",
    "Name": "/checkout-dapr-1",
    "State": { "Status": "running", "StartedAt": "2026-07-09T10:00:00.000000000Z" },
    "Config": {
      "Image": "daprio/daprd:1.15.0",
      "Labels": {
        "com.docker.compose.project": "checkout",
        "com.docker.compose.service": "checkout"
      },
      "Entrypoint": null,
      "Cmd": ["./daprd", "-app-id", "checkout", "-app-channel-address", "checkout-app", "-app-port", "8080", "-dapr-http-port", "3500", "-dapr-grpc-port", "50001"]
    },
    "NetworkSettings": { "Ports": { "3500/tcp": [ { "HostIp": "0.0.0.0", "HostPort": "3500" } ] } },
    "Mounts": []
  },
  {
    "Id": "id2",
    "Name": "/checkout-app-1",
    "State": { "Status": "exited", "StartedAt": "0001-01-01T00:00:00Z" },
    "Config": {
      "Image": "checkout-app",
      "Labels": {
        "com.docker.compose.project": "checkout",
        "com.docker.compose.service": "checkout-app"
      },
      "Entrypoint": ["/app/server"],
      "Cmd": null
    },
    "NetworkSettings": { "Ports": {} },
    "Mounts": []
  }
]`)
	return &fakeCRT{responses: map[string][]byte{
		"ps -aq":      []byte("id1\nid2\n"),
		"inspect id1": inspect,
	}}
}

// fakeRunnerWithStoppedDaprd returns a fake runner for a single stopped
// ("exited") daprd sidecar with no paired app container and no published
// ports.
func fakeRunnerWithStoppedDaprd(t *testing.T) *fakeCRT {
	t.Helper()
	inspect := []byte(`[
  {
    "Id": "id1",
    "Name": "/checkout-dapr-1",
    "State": { "Status": "exited", "StartedAt": "0001-01-01T00:00:00Z" },
    "Config": {
      "Image": "daprio/daprd:1.15.0",
      "Labels": {
        "com.docker.compose.project": "checkout",
        "com.docker.compose.service": "checkout"
      },
      "Entrypoint": null,
      "Cmd": ["./daprd", "-app-id", "checkout", "-app-channel-address", "checkout-app", "-app-port", "8080", "-dapr-http-port", "3500", "-dapr-grpc-port", "50001"]
    },
    "NetworkSettings": { "Ports": {} },
    "Mounts": []
  }
]`)
	return &fakeCRT{responses: map[string][]byte{
		"ps -aq":      []byte("id1\n"),
		"inspect id1": inspect,
	}}
}

func TestComposeScanIncludesStoppedContainers(t *testing.T) {
	src := NewComposeSource(fakeRunnerWithStoppedApp(t))
	results, err := src.Scanner()()
	require.NoError(t, err)
	require.Len(t, results, 1)
	r := results[0]
	require.Equal(t, StatusRunning, r.DaprdStatus)
	require.Equal(t, StatusStopped, r.AppStatus)
	require.False(t, r.DaprdStartedAt.IsZero())
	require.True(t, r.AppStartedAt.IsZero())
	require.Equal(t, "checkout-app", r.ComposeService+"-app") // app container paired
}

func TestComposeScanStoppedSidecarStillDiscovered(t *testing.T) {
	src := NewComposeSource(fakeRunnerWithStoppedDaprd(t))
	results, err := src.Scanner()()
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, StatusStopped, results[0].DaprdStatus)
	require.False(t, results[0].SidecarReachable)
	require.Equal(t, 0, results[0].HTTPPort)
	require.Empty(t, results[0].SidecarHint, "a stopped sidecar gets no publish-a-port hint")
}

// docsLayoutRunner mimics the Dapr docs compose layout: daprd joins the app's
// network namespace (network_mode: container:<app>) and publishes nothing.
func docsLayoutRunner(t *testing.T, appPorts string, daprdArgs string) *fakeCRT {
	t.Helper()
	inspect := []byte(`[
  {
    "Id": "dapr1", "Name": "/shop-daprd-1",
    "State": { "Status": "running", "StartedAt": "2026-07-09T10:00:00.000000000Z" },
    "Config": {
      "Image": "daprio/daprd:1.15.0",
      "Labels": { "com.docker.compose.project": "shop", "com.docker.compose.service": "daprd" },
      "Cmd": ["./daprd", "-app-id", "shop", ` + daprdArgs + `]
    },
    "HostConfig": { "NetworkMode": "container:app1" },
    "NetworkSettings": { "Ports": {} },
    "Mounts": []
  },
  {
    "Id": "app1", "Name": "/shop-app-1",
    "State": { "Status": "running", "StartedAt": "2026-07-09T10:00:00.000000000Z" },
    "Config": {
      "Image": "shop-app",
      "Labels": { "com.docker.compose.project": "shop", "com.docker.compose.service": "app" },
      "Entrypoint": ["/app/server"]
    },
    "HostConfig": { "NetworkMode": "shop_default" },
    "NetworkSettings": { "Ports": ` + appPorts + ` },
    "Mounts": []
  }
]`)
	return &fakeCRT{responses: map[string][]byte{
		"ps -aq":        []byte("dapr1\napp1\n"),
		"inspect dapr1": inspect,
	}}
}

func TestComposeDocsLayoutSidecarPorts(t *testing.T) {
	crt := docsLayoutRunner(t, `{
      "3500/tcp": [{"HostIp":"0.0.0.0","HostPort":"55010"}],
      "50001/tcp": [{"HostIp":"0.0.0.0","HostPort":"55011"}]}`, `"-app-port", "8080"`)
	results, err := NewComposeSource(crt).Scanner()()
	require.NoError(t, err)
	require.Len(t, results, 1)
	r := results[0]
	require.Equal(t, 55010, r.HTTPPort)
	require.Equal(t, 55011, r.GRPCPort)
	require.True(t, r.SidecarReachable)
	require.Empty(t, r.SidecarHint)
	require.Equal(t, "app1", r.AppContainerID, "namespace owner is the app container")
}

func TestComposeDocsLayoutUnpublished(t *testing.T) {
	crt := docsLayoutRunner(t, `{}`, `"-app-port", "8080"`)
	results, err := NewComposeSource(crt).Scanner()()
	require.NoError(t, err)
	require.Len(t, results, 1)
	r := results[0]
	require.False(t, r.SidecarReachable)
	require.Contains(t, r.SidecarHint, "3500")
	require.Contains(t, r.SidecarHint, "app")
}

func TestComposeAppLayoutUnchanged(t *testing.T) {
	src := NewComposeSource(newFakeCRT(t))
	results, err := src.Scanner()()
	require.NoError(t, err)
	require.Len(t, results, 1)
	r := results[0]
	require.Equal(t, 3500, r.HTTPPort)
	require.Equal(t, 0, r.GRPCPort)
	require.True(t, r.SidecarReachable)
}

func TestComposeRepeatedResourcesPath(t *testing.T) {
	crt := newFakeCRT(t)
	inspect := string(crt.responses["inspect aaa111"])
	inspect = strings.Replace(inspect, `"-resources-path", "/components",`, `"-resources-path", "/components", "-resources-path", "/actors",`, 1)
	inspect = strings.Replace(inspect,
		`{ "Type": "bind", "Source": "/Users/dev/saga/components", "Destination": "/components" },`,
		`{ "Type": "bind", "Source": "/Users/dev/saga/components", "Destination": "/components" },
      { "Type": "bind", "Source": "/Users/dev/saga/actors", "Destination": "/actors" },`, 1)
	crt.responses["inspect aaa111"] = []byte(inspect)
	results, err := NewComposeSource(crt).Scanner()()
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, []string{"/Users/dev/saga/components", "/Users/dev/saga/actors"}, results[0].ResourcePaths)
}

func TestComposeAppAddr(t *testing.T) {
	ports := `{"3500/tcp": [{"HostPort":"55010"}], "8080/tcp": [{"HostPort":"55012"}]}`
	// Docs layout, empty channel address: the namespace owner's service.
	results, err := NewComposeSource(docsLayoutRunner(t, ports, `"-app-port", "8080"`)).Scanner()()
	require.NoError(t, err)
	require.Equal(t, "localhost:55012", results[0].AppAddr)
	// Loopback channel address behaves the same.
	results, err = NewComposeSource(docsLayoutRunner(t, ports,
		`"-app-port", "8080", "-app-channel-address", "127.0.0.1"`)).Scanner()()
	require.NoError(t, err)
	require.Equal(t, "localhost:55012", results[0].AppAddr)
	// Explicit service name.
	results, err = NewComposeSource(docsLayoutRunner(t, ports,
		`"-app-port", "8080", "-app-channel-address", "app"`)).Scanner()()
	require.NoError(t, err)
	require.Equal(t, "localhost:55012", results[0].AppAddr)
	// Unpublished app port: unknown.
	results, err = NewComposeSource(docsLayoutRunner(t, `{"3500/tcp": [{"HostPort":"55010"}]}`,
		`"-app-port", "8080"`)).Scanner()()
	require.NoError(t, err)
	require.Empty(t, results[0].AppAddr)
	require.Contains(t, results[0].AppAddrHint, "port 8080 of app isn't published", "the reason names the port and container")
	// A published app port leaves no hint.
	results, err = NewComposeSource(docsLayoutRunner(t, ports, `"-app-port", "8080"`)).Scanner()()
	require.NoError(t, err)
	require.Empty(t, results[0].AppAddrHint)
}

// appJoinsDaprdRunner mimics the layout where the app joins daprd's network
// namespace (network_mode: container:<daprd>): daprd owns and publishes ports.
func appJoinsDaprdRunner(t *testing.T) *fakeCRT {
	t.Helper()
	inspect := []byte(`[
  {
    "Id": "dapr1", "Name": "/shop-daprd-1",
    "State": { "Status": "running", "StartedAt": "2026-07-09T10:00:00.000000000Z" },
    "Config": {
      "Image": "daprio/daprd:1.15.0",
      "Labels": { "com.docker.compose.project": "shop", "com.docker.compose.service": "daprd" },
      "Cmd": ["./daprd", "-app-id", "shop", "-app-port", "8080"]
    },
    "HostConfig": { "NetworkMode": "shop_default" },
    "NetworkSettings": { "Ports": {
      "3500/tcp": [{"HostIp":"0.0.0.0","HostPort":"55010"}],
      "50001/tcp": [{"HostIp":"0.0.0.0","HostPort":"55011"}],
      "8080/tcp": [{"HostIp":"0.0.0.0","HostPort":"55012"}]} },
    "Mounts": []
  },
  {
    "Id": "app1", "Name": "/shop-app-1",
    "State": { "Status": "running", "StartedAt": "2026-07-09T10:00:00.000000000Z" },
    "Config": {
      "Image": "shop-app",
      "Labels": { "com.docker.compose.project": "shop", "com.docker.compose.service": "app" },
      "Entrypoint": ["/app/server"]
    },
    "HostConfig": { "NetworkMode": "container:dapr1" },
    "NetworkSettings": { "Ports": {} },
    "Mounts": []
  }
]`)
	return &fakeCRT{responses: map[string][]byte{
		"ps -aq":        []byte("dapr1\napp1\n"),
		"inspect dapr1": inspect,
	}}
}

func TestComposeAppJoinsDaprdLayout(t *testing.T) {
	results, err := NewComposeSource(appJoinsDaprdRunner(t)).Scanner()()
	require.NoError(t, err)
	require.Len(t, results, 1)
	r := results[0]
	require.Equal(t, 55010, r.HTTPPort)
	require.Equal(t, 55011, r.GRPCPort)
	require.True(t, r.SidecarReachable)
	require.Empty(t, r.SidecarHint)
	require.Equal(t, "app1", r.AppContainerID, "app paired via its container:<daprd> network mode")
	require.Equal(t, "localhost:55012", r.AppAddr)
}
