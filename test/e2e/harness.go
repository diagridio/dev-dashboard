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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// repoRoot returns the absolute path to the repository root (two levels up
// from test/e2e).
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	return root
}

// dashboardBinary returns the path to the built dashboard binary, skipping the
// test if it is absent (build it with `make build`).
func dashboardBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(repoRoot(t), "bin", "diagrid-dev-dashboard")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("dashboard binary not built at %s; run `make build`", bin)
	}
	return bin
}

// freePort asks the kernel for a free TCP port and returns it.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// bootDashboard starts the dashboard binary in the given mode, waits for
// /api/health to return 200, and returns the base URL. The process is killed
// on test cleanup.
func bootDashboard(t *testing.T, mode string, extraEnv []string, args ...string) string {
	t.Helper()
	bin := dashboardBinary(t)
	port := freePort(t)
	base := fmt.Sprintf("http://127.0.0.1:%d", port)

	full := append([]string{
		"--mode", mode,
		"--port", fmt.Sprint(port),
		"--no-open",
	}, args...)

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, full...)
	cmd.Env = append(os.Environ(), extraEnv...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})

	waitFor(t, 30*time.Second, func() bool {
		res, err := http.Get(base + "/api/health")
		if err != nil {
			return false
		}
		_ = res.Body.Close()
		return res.StatusCode == http.StatusOK
	})
	return base
}

// getJSON performs a GET and returns the raw body and status code.
func getJSON(t *testing.T, baseURL, path string) (string, int) {
	t.Helper()
	res, err := http.Get(baseURL + path)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return string(b), res.StatusCode
}

// waitFor polls cond every 500ms until it returns true or the deadline elapses,
// failing the test on timeout.
func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	waitForMsg(t, d, cond, nil)
}

// waitForMsg is waitFor with context on timeout: when describe is non-nil, its
// result (for example the last response seen) is added to the failure message.
func waitForMsg(t *testing.T, d time.Duration, cond func() bool, describe func() string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	if describe != nil {
		t.Fatalf("condition not met within %s: %s", d, describe())
	}
	t.Fatalf("condition not met within %s", d)
}

// requireDocker skips the test if the docker CLI is not on PATH.
func requireDocker(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH; skipping e2e")
	}
}

// requireDotnet skips the test if the dotnet CLI is not on PATH.
func requireDotnet(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("dotnet"); err != nil {
		t.Skip("dotnet not on PATH; skipping e2e")
	}
}

// daprRuntimeAtLeast reports whether DAPR_RUNTIME_VERSION (the version the
// compose/testcontainers fixtures run; default 1.18.1, matching the fixture
// defaults) is at least major.minor.
func daprRuntimeAtLeast(t *testing.T, major, minor int) bool {
	t.Helper()
	v := os.Getenv("DAPR_RUNTIME_VERSION")
	if v == "" {
		v = "1.18.1"
	}
	var maj, min int
	_, err := fmt.Sscanf(v, "%d.%d", &maj, &min)
	require.NoErrorf(t, err, "parse DAPR_RUNTIME_VERSION %q", v)
	return maj > major || (maj == major && min >= minor)
}

// requireWfappSDK logs the go-sdk version compiled into wfapp and, when
// GO_SDK_VERSION is set (CI pairs it with the Dapr runtime line), requires
// that the build arg actually took effect.
func requireWfappSDK(t *testing.T, got string) {
	t.Helper()
	got = strings.TrimSpace(got)
	t.Logf("wfapp go-sdk: %s", got)
	if want := os.Getenv("GO_SDK_VERSION"); want != "" {
		require.Equal(t, want, got, "wfapp was not built with GO_SDK_VERSION")
	}
}
