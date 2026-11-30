//go:build e2e

package e2e_test

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// tcActorSeed is the actor state value the Testcontainers actorapp seeds. It
// differs from every other actor e2e seed (TestActorAssertDaprRun writes 7 to
// the dapr init Redis), so state read from the wrong store fails.
const tcActorSeed = "13"

// TestTestcontainersDiscovery builds the wfapp and actorapp images, launches
// the testcontainers fixture session, then boots the dashboard in
// test-containers mode and asserts it discovers the sidecars, the
// tar-extracted component, the workflow instance and the actor pages through
// the real HTTP API.
//
// The fixture's store is named "statestore", the same name as the component
// `dapr init` writes (Redis on localhost:6379). The actor state must come
// from the session's own Redis: the test checks the value actorapp seeded
// there.
func TestTestcontainersDiscovery(t *testing.T) {
	requireDocker(t)
	if out, _ := exec.Command("docker", "ps", "-q", "--filter", "name=^dapr_redis$").Output(); len(strings.TrimSpace(string(out))) > 0 {
		t.Log("dapr init Redis (dapr_redis) is running: the same-named statestore clash is in play")
	} else {
		t.Log("dapr init Redis (dapr_redis) isn't running: the statestore name clash isn't exercised")
	}

	// Build the wfapp image the fixture references (context = test/e2e).
	// GO_SDK_VERSION (set by CI) pairs wfapp's go-sdk with the Dapr runtime.
	build := exec.Command("docker", "build",
		"-t", "tcfixture-wfapp",
		"-f", "fixtures/compose/Dockerfile.wfapp",
		"--build-arg", "GO_SDK_VERSION="+os.Getenv("GO_SDK_VERSION"),
		".")
	out, err := build.CombinedOutput()
	require.NoErrorf(t, err, "docker build wfapp: %s", out)
	sdk, err := exec.Command("docker", "run", "--rm", "tcfixture-wfapp", "-sdk-version").Output()
	require.NoError(t, err, "wfapp -sdk-version")
	requireWfappSDK(t, string(sdk))

	build = exec.Command("docker", "build",
		"-t", "tcfixture-actorapp",
		"-f", "fixtures/compose/Dockerfile.actorapp",
		"--build-arg", "GO_SDK_VERSION="+os.Getenv("GO_SDK_VERSION"),
		".")
	out, err = build.CombinedOutput()
	require.NoErrorf(t, err, "docker build actorapp: %s", out)

	// Build the fixture into a real binary and run it directly, rather than
	// via `go run .`: `go run` spawns the compiled binary as a *child*
	// process and does not reliably forward signals to it, so a SIGTERM
	// aimed at the `go run` wrapper can leave the actual fixture process
	// (and therefore its containers) running well past test cleanup.
	// Running the binary directly means the signal below reaches the
	// fixture's own signal handler, which explicitly terminates its
	// containers and network.
	fixBinDir := t.TempDir()
	fixBin := filepath.Join(fixBinDir, "tcfixture")
	buildFix := exec.Command("go", "build", "-o", fixBin, ".")
	buildFix.Dir = "fixtures/testcontainers"
	out, err = buildFix.CombinedOutput()
	require.NoErrorf(t, err, "build tcfixture: %s", out)

	// Deliberately plain exec.Command, not CommandContext: a context tied to
	// this test function would have its cancel() fire (via defer, as soon as
	// the test function returns) *before* the SIGTERM sent by the t.Cleanup
	// below runs, and os/exec reacts to context cancellation by SIGKILLing
	// the process immediately — pre-empting the fixture's own graceful
	// container-termination handler and leaving stray containers behind.
	// t.Cleanup's SIGTERM below is the only shutdown signal this process
	// gets; the test's own -timeout is the backstop against a hang.
	fix := exec.Command(fixBin)
	fix.Dir = "fixtures/testcontainers"
	fix.Env = append(os.Environ(), "ACTORAPP_SEED_COUNT="+tcActorSeed)
	fix.Stderr = os.Stderr
	stdout, err := fix.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, fix.Start())
	t.Cleanup(func() {
		_ = fix.Process.Signal(syscall.SIGTERM)
		_ = fix.Wait()
	})

	// Wait for the fixture to report ready.
	ready := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if strings.Contains(sc.Text(), "TCFIXTURE_READY") {
				close(ready)
				return
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(3 * time.Minute):
		t.Fatal("fixture did not become ready")
	}

	base := bootDashboard(t, "test-containers", nil)

	// Apps: sidecar discovered with source=testcontainers.
	waitFor(t, 30*time.Second, func() bool {
		body, _ := getJSON(t, base, "/api/apps/")
		return strings.Contains(body, `"source":"testcontainers"`)
	})

	// Components: statestore tar-extracted from the running container (its
	// path is "<container>:/components/statestore.yaml"; the dapr init
	// statestore, listed too, has a host path).
	waitFor(t, 30*time.Second, func() bool {
		body, _ := getJSON(t, base, "/api/resources/?kind=component")
		var comps []struct{ Name, Path string }
		if json.Unmarshal([]byte(body), &comps) != nil {
			return false
		}
		for _, c := range comps {
			if c.Name == "statestore" && strings.HasSuffix(c.Path, ":/components/statestore.yaml") {
				return true
			}
		}
		return false
	})

	// Workflows: instance visible via the daprd sidecar's gRPC
	// workflow-management API (not the store read path). Generous timeout
	// because the fixture reports ready as soon as the containers have
	// started, not once the workflow has actually completed inside wfapp.
	waitFor(t, 90*time.Second, func() bool {
		body, status := getJSON(t, base, "/api/workflows/")
		return status == 200 && strings.Contains(body, "e2e-order-1")
	})
	// The approval workflow's indefinite external-event wait, read over the
	// sidecar's gRPC API.
	requireApprovalWait(t, base, "wfapp", 90*time.Second)

	// Actors: the store, sidecar and app addresses resolve to the session's
	// published ports, and the state is the session Redis's seeded value.
	assertActors(t, base, withTimerCheck(t, base, actorExpect{
		AppID: "actorapp", Type: "Counter", IDs: []string{"a", "b", "c"},
		StateValue: tcActorSeed, IdleTimeout: "15m", Reminder: "tick",
	}))
}
