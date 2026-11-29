//go:build e2e

package e2e_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// requireDaprCLI skips the test if the `dapr` CLI is not on PATH. The Aspire
// CommunityToolkit Dapr integration shells out to `dapr run` to launch the
// sidecar, and workflows additionally need the placement/scheduler services
// a prior `dapr init` starts — a dependency surface broader than
// requireDotnet/requireDocker, so without this guard a machine lacking the
// dapr CLI would hang rather than skip.
func requireDaprCLI(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("dapr"); err != nil {
		t.Skip("dapr CLI not on PATH; skipping aspire e2e")
	}
}

// aspireVariant is one way of running the dashboard under the e2e AppHost,
// selected by E2E_ASPIRE_VARIANT (fixtures/aspire/AppHost/Program.cs).
type aspireVariant struct {
	// name is the E2E_ASPIRE_VARIANT value ("" is the original fixture).
	name string
	// container runs the dashboard image built from this repository.
	container bool
	// pinnedAppPort gives actorservice a fixed, unproxied app port.
	pinnedAppPort bool
	// seed is actorservice's SEED_COUNT ("" when the variant doesn't run
	// actorservice). Distinct from the other tests' values, so state read
	// from a store another test wrote fails.
	seed string
}

// TestAspireDiscovery runs a real .NET Aspire AppHost that launches a .NET
// Dapr workflow app (orderservice) and the dashboard, once per variant:
//
//   - contract-executable: the dashboard binary as a plain executable in
//     aspire mode with a hand-written DEVDASHBOARD_APP_* contract. It asserts
//     the dashboard discovers the app, its component and the workflow
//     instance, and that gated routes are absent.
//   - integration-container and integration-executable: the dashboard added
//     with the vendored dashboard-aspire integration (AddDiagridDashboard), as
//     a container built from this repository and as the binary. The
//     integration writes the contract (no hand-written variables). Both
//     assert the workflow checks above and the actor pages of actorservice, a
//     .NET actor app.
//   - plain-executable-pinned-port: the binary as a plain executable in
//     aspire mode with no contract, so it scans host processes, and
//     actorservice on a pinned app port that no DCP proxy listens on. It
//     asserts the actor pages.
func TestAspireDiscovery(t *testing.T) {
	requireDotnet(t)
	requireDocker(t)
	requireDaprCLI(t)

	bin := dashboardBinary(t)

	// Build first, then run the compiled native apphost binary directly rather
	// than `dotnet run --project AppHost`: `dotnet run` spawns the apphost as a
	// *child* process and does not reliably forward signals to it (the same
	// wrapper-process problem as `go run`, see testcontainers_e2e_test.go). A
	// SIGTERM aimed at the `dotnet run` wrapper would leave the actual
	// AppHost process — and everything it orchestrates (daprd, OrderService,
	// ActorService, the dashboard) — running well past test cleanup.
	build := exec.Command("dotnet", "build", "AppHost")
	build.Dir = "fixtures/aspire"
	out, err := build.CombinedOutput()
	require.NoErrorf(t, err, "dotnet build AppHost: %s", out)

	apphostBin, err := filepath.Abs("fixtures/aspire/AppHost/bin/Debug/net10.0/AppHost")
	require.NoError(t, err)
	require.FileExistsf(t, apphostBin, "expected the AppHost build to produce a native launcher at %s", apphostBin)

	t.Run("contract-executable", func(t *testing.T) {
		base, daprHTTPPort := runAspireAppHost(t, apphostBin, bin, aspireVariant{})
		assertAspireWorkflows(t, base, daprHTTPPort, true)
	})
	t.Run("integration-container", func(t *testing.T) {
		v := aspireVariant{name: "integration-container", container: true, seed: "14"}
		base, daprHTTPPort := runAspireAppHost(t, apphostBin, bin, v)
		assertAspireWorkflows(t, base, daprHTTPPort, false)
		assertAspireActors(t, base, v)
	})
	t.Run("integration-executable", func(t *testing.T) {
		v := aspireVariant{name: "integration-executable", seed: "15"}
		base, daprHTTPPort := runAspireAppHost(t, apphostBin, bin, v)
		assertAspireWorkflows(t, base, daprHTTPPort, false)
		assertAspireActors(t, base, v)
	})
	t.Run("plain-executable-pinned-port", func(t *testing.T) {
		v := aspireVariant{name: "plain-executable-pinned-port", pinnedAppPort: true, seed: "16"}
		base, _ := runAspireAppHost(t, apphostBin, bin, v)
		assertAspireActors(t, base, v)
	})
}

// runAspireAppHost starts Redis and the AppHost for one variant, waits for
// the dashboard to answer (and, when the variant runs actorservice, for it to
// seed its actors), and returns the dashboard's base URL and orderservice's
// daprd HTTP port. Everything is stopped on test cleanup.
func runAspireAppHost(t *testing.T, apphostBin, bin string, v aspireVariant) (string, int) {
	t.Helper()

	// All host-facing ports are OS-assigned at runtime (like the compose and
	// testcontainers fixtures), never hardcoded: the dashboard port, the Redis
	// host port, the orderservice daprd HTTP port and actorservice's pinned
	// app port. They are handed to the AppHost via env vars, which pins its
	// resources to them.
	ports := distinctFreePorts(t, 4)
	port, redisPort, daprHTTPPort, appPort := ports[0], ports[1], ports[2], ports[3]
	base := fmt.Sprintf("http://127.0.0.1:%d", port)

	// The Dapr state-store component, written at test time with the chosen
	// Redis port. The daprd sidecars load it (via DaprSidecarOptions
	// ResourcesPaths) and the dashboard reads it (DEVDASHBOARD_RESOURCES_PATH
	// or DEVDASHBOARD_STATESTORE_FILE); both point at this temp dir. Component
	// name is distinctive so the store election keys on it.
	componentsDir := t.TempDir()
	writeAspireComponent(t, componentsDir, fmt.Sprintf("127.0.0.1:%d", redisPort))

	env := append(os.Environ(),
		"E2E_ASPIRE_VARIANT="+v.name,
		"DASH_BIN="+bin,
		"DASH_PORT="+fmt.Sprint(port),
		"ORDERSERVICE_DAPR_HTTP_PORT="+fmt.Sprint(daprHTTPPort),
		"COMPONENTS_DIR="+componentsDir,
	)
	if v.seed != "" {
		env = append(env, "ACTORSERVICE_SEED_COUNT="+v.seed)
	}
	if v.pinnedAppPort {
		env = append(env, "ACTORSERVICE_APP_PORT="+fmt.Sprint(appPort))
	}

	// Redis is published on loopback, except for the dashboard container on
	// Linux: it reaches the host through host.docker.internal (the docker
	// bridge gateway), which a loopback-only port doesn't answer on.
	redisBind := "127.0.0.1"
	if v.container {
		image, tag := aspireDashboardImage(t)
		// The container reads the same component the sidecars load
		// (redisHost 127.0.0.1): under aspire container posture the dashboard
		// itself dials loopback store hosts through host.docker.internal.
		env = append(env, "DASH_IMAGE="+image, "DASH_IMAGE_TAG="+tag)
		if runtime.GOOS == "linux" {
			redisBind = "0.0.0.0"
		}
	}

	// Start Redis (the actor state store) and wait until it accepts connections
	// BEFORE launching the AppHost. The daprd sidecar loads the state-store
	// component at startup and fatally exits if Redis isn't reachable, and
	// Aspire starts the sidecar outside its WaitFor graph — so an
	// Aspire-managed Redis container races the sidecar and loses under load
	// (the sidecar dies with "connection refused" and the app never becomes
	// healthy). Owning Redis here, ready-first, makes that init race-free.
	redisName := fmt.Sprintf("e2e-aspire-redis-%d", redisPort)
	_ = exec.Command("docker", "rm", "-f", redisName).Run() // clear any stale container
	runRedis := exec.Command("docker", "run", "-d", "--rm",
		"--name", redisName,
		"-p", fmt.Sprintf("%s:%d:6379", redisBind, redisPort),
		"redis:7-alpine")
	if out, err := runRedis.CombinedOutput(); err != nil {
		t.Fatalf("docker run redis: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", redisName).Run() })
	waitFor(t, 30*time.Second, func() bool {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", redisPort), time.Second)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	})

	apphost := exec.Command(apphostBin)
	apphost.Dir = "fixtures/aspire/AppHost"
	apphost.Env = env
	// The AppHost forwards every resource's log lines to its stdout;
	// actorservice prints ACTORS_SEEDED once its actors, reminder and timer
	// exist.
	seeded := &lineLogger{t: t, mark: "ACTORS_SEEDED", seen: make(chan struct{})}
	apphost.Stdout = seeded
	apphost.Stderr = os.Stderr
	require.NoError(t, apphost.Start())
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = apphost.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = apphost.Process.Signal(syscall.SIGTERM)
		<-exited
	})

	// Wait for the dashboard (launched by Aspire) to answer. NuGet restore +
	// build + Dapr sidecar/placement handshake can take several minutes on a
	// cold cache. Fail at once if the AppHost exits instead.
	healthDeadline := time.Now().Add(5 * time.Minute)
	for {
		res, err := http.Get(base + "/api/health")
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				break
			}
		}
		select {
		case <-exited:
			t.Fatalf("AppHost exited before the dashboard answered: %v", waitErr)
		case <-time.After(500 * time.Millisecond):
		}
		if time.Now().After(healthDeadline) {
			t.Fatal("dashboard did not answer /api/health within 5m")
		}
	}

	if v.seed != "" {
		select {
		case <-seeded.seen:
		case <-exited:
			t.Fatalf("AppHost exited before actorservice seeded its actors: %v", waitErr)
		case <-time.After(3 * time.Minute):
			t.Fatal("actorservice did not seed its actors within 3m")
		}
	}
	return base, daprHTTPPort
}

// assertAspireWorkflows checks orderservice: listed from the env contract,
// its sidecar healthy, the workflow instance e2e-order-1, and the routes
// aspire mode gates off. withComponent also checks the component list,
// which only the hand-written contract fills (DEVDASHBOARD_RESOURCES_PATH).
func assertAspireWorkflows(t *testing.T, base string, daprHTTPPort int, withComponent bool) {
	t.Helper()

	// Apps: orderservice discovered via the env contract, source=aspire.
	waitFor(t, 60*time.Second, func() bool {
		body, _ := getJSON(t, base, "/api/apps/")
		return strings.Contains(body, `"appId":"orderservice"`) &&
			strings.Contains(body, `"source":"aspire"`)
	})

	// dumpDiag surfaces why the orderservice sidecar isn't working: the
	// dashboard's view of the app (health + any recorded error) and a direct
	// probe of the sidecar's own HTTP port. Aspire runs headless here
	// (DisableDashboard), so this and the forwarded resource logs are the
	// only window into the sidecar's state from CI.
	dumpDiag := func(context string) {
		t.Logf("DIAG [%s] --------------------------------", context)
		body, status := getJSON(t, base, "/api/apps/")
		t.Logf("DIAG /api/apps/ (status %d): %s", status, body)
		// Bounded client: the sidecar accepts connections even while its runtime
		// is stuck initializing, so an unbounded GET to /v1.0/metadata hangs.
		probe := &http.Client{Timeout: 5 * time.Second}
		for _, path := range []string{"/v1.0/metadata", "/v1.0/healthz"} {
			url := fmt.Sprintf("http://127.0.0.1:%d%s", daprHTTPPort, path)
			res, err := probe.Get(url)
			if err != nil {
				t.Logf("DIAG sidecar %s: ERROR %v", path, err)
				continue
			}
			b, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			t.Logf("DIAG sidecar %s: status %d body %s", path, res.StatusCode, string(b))
		}
	}

	// The daprd sidecar must actually be up before workflows can run — its
	// health is enriched from a live /v1.0/metadata call. Assert it here (with
	// a generous window for the placement/scheduler handshake) so a sidecar
	// that never initializes its actor/workflow runtime fails at this
	// diagnostic point rather than silently timing out at the workflow step
	// below. App discovery above is satisfied by the env contract alone and
	// does not prove the sidecar works.
	healthy := false
	healthDeadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(healthDeadline) {
		body, _ := getJSON(t, base, "/api/apps/")
		if strings.Contains(body, `"health":"healthy"`) {
			healthy = true
			break
		}
		time.Sleep(2 * time.Second)
	}
	if !healthy {
		dumpDiag("sidecar never healthy")
		t.Fatal("orderservice sidecar never became healthy within 3m")
	}

	// Components: e2easpirestatestore from DEVDASHBOARD_RESOURCES_PATH.
	if withComponent {
		waitFor(t, 30*time.Second, func() bool {
			body, _ := getJSON(t, base, "/api/resources/?kind=component")
			return strings.Contains(body, "e2easpirestatestore")
		})
	}

	// Workflows: instance from the test's Redis.
	scheduled := false
	wfDeadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(wfDeadline) {
		body, status := getJSON(t, base, "/api/workflows/")
		if status == 200 && strings.Contains(body, "e2e-order-1") {
			scheduled = true
			break
		}
		time.Sleep(2 * time.Second)
	}
	if !scheduled {
		dumpDiag("workflow instance never appeared")
		t.Fatal("workflow instance e2e-order-1 never appeared within 90s")
	}
	// The .NET SDK's indefinite external-event wait: its timer origin and
	// the event that ended it.
	requireApprovalWait(t, base, "orderservice", 90*time.Second)

	// Negative: controlplane and per-app logs are gated off in aspire mode.
	_, status := getJSON(t, base, "/api/controlplane/")
	require.Equal(t, http.StatusNotFound, status)
	_, status = getJSON(t, base, "/api/apps/orderservice/logs")
	require.Equal(t, http.StatusNotFound, status)
}

// assertAspireActors checks actorservice's actor pages (the .NET twin of
// actorapp), with the timer check on Dapr 1.19+.
func assertAspireActors(t *testing.T, base string, v aspireVariant) {
	t.Helper()
	want := actorExpect{
		AppID: "actorservice", Type: "Counter", IDs: []string{"a", "b", "c"},
		StateValue: v.seed, IdleTimeout: "15m", Reminder: "tick",
	}
	assertActors(t, base, withTimerCheck(t, base, want))
}

// writeAspireComponent writes the e2easpirestatestore component (a Redis
// actor state store at redisHost) into dir.
func writeAspireComponent(t *testing.T, dir, redisHost string) {
	t.Helper()
	component := fmt.Sprintf(`apiVersion: dapr.io/v1alpha1
kind: Component
metadata:
  name: e2easpirestatestore
spec:
  type: state.redis
  version: v1
  metadata:
  - name: redisHost
    value: %s
  - name: actorStateStore
    value: "true"
`, redisHost)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "e2easpirestatestore.yaml"), []byte(component), 0o644))
}

// aspireDashboardImage builds the dashboard image from this repository (the
// published image predates the contract the integration writes) and returns
// its name and tag. The image is removed on test cleanup.
func aspireDashboardImage(t *testing.T) (string, string) {
	t.Helper()
	const image = "e2e-aspire-dash"
	tag := fmt.Sprint(time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "build", "-t", image+":"+tag, repoRoot(t)).CombinedOutput()
	require.NoErrorf(t, err, "docker build dashboard image: %s", out)
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "-f", image+":"+tag).Run() })
	return image, tag
}

// distinctFreePorts returns n free ports, no two the same. freePort closes
// its listener before returning, so two calls can (rarely) hand back the same
// ephemeral port; re-roll on any clash.
func distinctFreePorts(t *testing.T, n int) []int {
	t.Helper()
	seen := map[int]bool{}
	var ports []int
	for len(ports) < n {
		p := freePort(t)
		if !seen[p] {
			seen[p] = true
			ports = append(ports, p)
		}
	}
	return ports
}
