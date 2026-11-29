//go:build e2e

package e2e_test

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestHarnessBootsDashboard proves the harness can build/locate the binary,
// boot it, and reach its HTTP surface — no external runtime required. It boots
// in dapr-run mode with no apps present; discovery simply returns an empty list.
func TestHarnessBootsDashboard(t *testing.T) {
	base := bootDashboard(t, "dapr-run", nil)

	_, status := getJSON(t, base, "/api/health")
	require.Equal(t, http.StatusOK, status)

	body, status := getJSON(t, base, "/api/version")
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, body, "version")

	// Apps endpoint responds with valid JSON (an array), even when empty.
	body, status = getJSON(t, base, "/api/apps/")
	require.Equal(t, http.StatusOK, status)
	require.True(t, body == "[]" || body[0] == '[', "expected JSON array, got %q", body)
}

// requireDaprInit skips the test unless dapr, daprd and the dapr_redis,
// dapr_placement and dapr_scheduler containers from `dapr init` are present.
func requireDaprInit(t *testing.T) {
	t.Helper()
	requireDocker(t)
	if _, err := exec.LookPath("dapr"); err != nil {
		t.Skip("dapr CLI not on PATH; skipping e2e")
	}
	home, _ := os.UserHomeDir()
	if _, err := exec.LookPath("daprd"); err != nil {
		if _, statErr := os.Stat(filepath.Join(home, ".dapr", "bin", "daprd")); statErr != nil {
			t.Skip("daprd not found on PATH or in ~/.dapr/bin; skipping e2e")
		}
	}
	out, err := exec.Command("docker", "ps", "--format", "{{.Names}}").Output()
	if err != nil {
		t.Skipf("docker ps failed: %v", err)
	}
	for _, name := range []string{"dapr_redis", "dapr_placement", "dapr_scheduler"} {
		if !strings.Contains(string(out), name) {
			t.Skipf("%s container not running (run `dapr init`); skipping e2e", name)
		}
	}
}

// TestActorAssertDaprRun runs actorapp under `dapr run` against the
// `dapr init` redis/placement/scheduler, boots the dashboard in dapr-run mode
// and checks the actor pages' API end to end.
func TestActorAssertDaprRun(t *testing.T) {
	requireDaprInit(t)

	appPort := freePort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	// The app's own actor state store: the redis from `dapr init`, flagged
	// actorStateStore, so the dashboard finds it under the app's resources.
	resDir := t.TempDir()
	comp := "apiVersion: dapr.io/v1alpha1\n" +
		"kind: Component\n" +
		"metadata:\n  name: statestore\n" +
		"spec:\n  type: state.redis\n  version: v1\n  metadata:\n" +
		"  - name: redisHost\n    value: localhost:6379\n" +
		"  - name: redisPassword\n    value: \"\"\n" +
		"  - name: actorStateStore\n    value: \"true\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(resDir, "statestore.yaml"), []byte(comp), 0o644))

	cmd := exec.CommandContext(ctx, "dapr", "run",
		"--app-id", "actorapp",
		"--resources-path", resDir,
		"--app-port", fmt.Sprint(appPort),
		"--dapr-http-port", fmt.Sprint(freePort(t)),
		"--dapr-grpc-port", fmt.Sprint(freePort(t)),
		"--metrics-port", fmt.Sprint(freePort(t)),
		"--", "go", "run", ".")
	cmd.Dir = "actorapp" // relative to this test package (test/e2e)
	timer := daprRuntimeAtLeast(t, 1, 19)
	if timer {
		cmd.Env = append(os.Environ(), "ACTORAPP_TIMER=1")
	}
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	// SIGINT makes `dapr run` stop daprd and the app too.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})

	seeded := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := sc.Text()
			t.Log(line)
			if strings.Contains(line, "ACTORS_SEEDED") {
				close(seeded)
			}
		}
	}()
	select {
	case <-seeded:
	case <-ctx.Done():
		t.Fatal("actorapp did not seed within timeout")
	}

	base := bootDashboard(t, "dapr-run", nil)
	want := actorExpect{AppID: "actorapp", Type: "Counter", IDs: []string{"a", "b", "c"}, Reminder: "tick"}
	if timer {
		want.Timer = "beat"
	}
	assertActors(t, base, want)
}
