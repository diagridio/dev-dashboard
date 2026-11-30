//go:build e2e

package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

// TestActorAssertDaprRun runs actorapp under a plain `dapr run` (no
// --resources-path, so daprd loads the `dapr init` defaults from
// ~/.dapr/components) against the `dapr init` redis/placement/scheduler, boots
// the dashboard in dapr-run mode and checks the actor pages' API end to end.
// It pins that a plain `dapr run` app's actor state is read from its own
// ~/.dapr/components statestore.
func TestActorAssertDaprRun(t *testing.T) {
	requireDaprInit(t)

	const seedCount = "7"
	appPort := freePort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "dapr", "run",
		"--app-id", "actorapp",
		"--app-port", fmt.Sprint(appPort),
		"--dapr-http-port", fmt.Sprint(freePort(t)),
		"--dapr-grpc-port", fmt.Sprint(freePort(t)),
		"--metrics-port", fmt.Sprint(freePort(t)),
		"--", "go", "run", ".")
	cmd.Dir = "actorapp" // relative to this test package (test/e2e)
	cmd.Env = append(os.Environ(), "SEED_COUNT="+seedCount)
	cmd.Stderr = os.Stderr
	out := &lineLogger{t: t, mark: "ACTORS_SEEDED", seen: make(chan struct{})}
	cmd.Stdout = out
	// SIGINT makes `dapr run` stop daprd and the app too. WaitDelay bounds
	// Wait if a child keeps stdout open after that.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	require.NoError(t, cmd.Start())
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	// Wait returns only after the last stdout write, so nothing logs after
	// the test ends.
	t.Cleanup(func() {
		cancel()
		<-exited
	})

	select {
	case <-out.seen:
	case <-exited:
		t.Fatalf("dapr run exited before actorapp seeded: %v", waitErr)
	case <-ctx.Done():
		t.Fatal("actorapp did not seed within timeout")
	}

	base := bootDashboard(t, "dapr-run", nil)
	want := actorExpect{
		AppID: "actorapp", Type: "Counter", IDs: []string{"a", "b", "c"},
		StateValue: seedCount, IdleTimeout: "15m", Reminder: "tick",
	}
	assertActors(t, base, withTimerCheck(t, base, want))
}

// TestActorsNextDaprRun runs actorsnextapp (a .NET Dapr.Actors.Next app)
// under a plain `dapr run` with a gRPC app channel, boots the dashboard in
// dapr-run mode and checks that the actor pages read Actors.Next keys and
// state envelopes. Actors.Next needs Dapr 1.19+; like the data-reference
// scenario, the test reads the runtime line from DAPR_RUNTIME_VERSION.
func TestActorsNextDaprRun(t *testing.T) {
	if !daprRuntimeAtLeast(t, 1, 19) {
		t.Skip("Actors.Next needs Dapr 1.19+ (set DAPR_RUNTIME_VERSION)")
	}
	requireDaprInit(t)
	if _, err := exec.LookPath("dotnet"); err != nil {
		t.Skip("dotnet not on PATH; skipping Actors.Next e2e")
	}

	const appID, seedCount = "actorsnext", "7"
	httpPort, channelPort, daprHTTPPort := freePort(t), freePort(t), freePort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "dapr", "run",
		"--app-id", appID,
		"--app-protocol", "grpc",
		"--app-port", fmt.Sprint(channelPort),
		"--dapr-http-port", fmt.Sprint(daprHTTPPort),
		"--dapr-grpc-port", fmt.Sprint(freePort(t)),
		"--metrics-port", fmt.Sprint(freePort(t)),
		"--", "dotnet", "run")
	cmd.Dir = "actorsnextapp" // relative to this test package (test/e2e)
	cmd.Env = append(os.Environ(),
		"SEED_COUNT="+seedCount,
		fmt.Sprintf("Kestrel__Endpoints__Http__Url=http://localhost:%d", httpPort),
		fmt.Sprintf("Kestrel__Endpoints__DaprAppChannel__Url=http://localhost:%d", channelPort),
	)
	cmd.Stderr = os.Stderr
	out := &lineLogger{t: t, mark: "ACTORS_NEXT_SEEDED", seen: make(chan struct{}), failMark: "ACTORS_NEXT_SEED_FAILED", failed: make(chan struct{})}
	cmd.Stdout = out
	// SIGINT makes `dapr run` stop daprd and the app too. WaitDelay bounds
	// Wait if a child keeps stdout open after that.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	require.NoError(t, cmd.Start())
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		cancel()
		<-exited
	})

	select {
	case <-out.seen:
	case <-out.failed:
		t.Fatal("actorsnextapp reported ACTORS_NEXT_SEED_FAILED")
	case <-exited:
		t.Fatalf("dapr run exited before actorsnextapp seeded: %v", waitErr)
	case <-ctx.Done():
		t.Fatal("actorsnextapp did not seed within timeout")
	}
	// Reminders live in the scheduler by actor type and ID, not app ID, so
	// delete "Tick" while daprd still runs rather than leave it to fire an
	// hour later. This is hygiene so no reminder is left behind in the
	// scheduler (the type is "NextCounter", so it no longer collides with
	// actorapp's "Counter"). Cleanups run last-in first-out, so this runs
	// before dapr run is stopped.
	t.Cleanup(func() {
		req, err := http.NewRequest(http.MethodDelete,
			fmt.Sprintf("http://127.0.0.1:%d/v1.0/actors/NextCounter/a/reminders/Tick", daprHTTPPort), nil)
		if err != nil {
			return
		}
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
		}
	})

	base := bootDashboard(t, "dapr-run", nil)
	assertActorsNext(t, base, appID, seedCount)
}

// appRuntimeVersion waits for the dashboard to list appID with the runtime
// version its sidecar reports, and returns it.
func appRuntimeVersion(t *testing.T, base, appID string) string {
	t.Helper()
	var v string
	waitFor(t, 60*time.Second, func() bool {
		body, status := getJSON(t, base, "/api/apps/")
		if status != http.StatusOK {
			return false
		}
		var apps []struct {
			AppID          string `json:"appId"`
			RuntimeVersion string `json:"runtimeVersion"`
		}
		if json.Unmarshal([]byte(body), &apps) != nil {
			return false
		}
		for _, a := range apps {
			if a.AppID == appID && a.RuntimeVersion != "" {
				v = a.RuntimeVersion
				return true
			}
		}
		return false
	})
	return v
}

// runtimeAtLeast reports whether a "major.minor[.patch]" version is at least
// major.minor. An unparsable version reports false.
func runtimeAtLeast(v string, major, minor int) bool {
	var maj, min int
	if _, err := fmt.Sscanf(v, "%d.%d", &maj, &min); err != nil {
		return false
	}
	return maj > major || (maj == major && min >= minor)
}

// lineLogger is a cmd.Stdout that logs each line to the test and closes seen
// once, on the first line containing mark. exec's copy goroutine is its only
// writer.
type lineLogger struct {
	t    *testing.T
	mark string
	seen chan struct{}
	once sync.Once
	buf  []byte

	// failMark, when set, closes failed on the first line containing it.
	failMark string
	failed   chan struct{}
	failOnce sync.Once
}

func (l *lineLogger) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := string(l.buf[:i])
		l.buf = l.buf[i+1:]
		l.t.Log(line)
		if strings.Contains(line, l.mark) {
			l.once.Do(func() { close(l.seen) })
		}
		if l.failMark != "" && strings.Contains(line, l.failMark) {
			l.failOnce.Do(func() { close(l.failed) })
		}
	}
}
