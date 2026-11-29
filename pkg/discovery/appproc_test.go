//go:build unit

package discovery

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeResolver struct {
	cmd string
	ok  bool
}

func (f fakeResolver) CommandForPort(int) (string, bool) { return f.cmd, f.ok }
func (f fakeResolver) PIDForPort(int) (int, bool)        { return 0, false }
func (f fakeResolver) ParentPID(int) (int, bool)         { return 0, false }
func (f fakeResolver) ParentCommand(int) (string, bool)  { return "", false }

func TestAppRuntime(t *testing.T) {
	t.Run("known primary command — no fallback needed", func(t *testing.T) {
		// Resolver would return python, but primary already resolves to dotnet.
		got, isAspire := appRuntime("dotnet run", 5467, fakeResolver{cmd: "python app.py", ok: true})
		require.Equal(t, "dotnet", got)
		require.False(t, isAspire)
	})

	t.Run("empty command, fallback resolves dotnet from app port", func(t *testing.T) {
		got, isAspire := appRuntime("", 5467, fakeResolver{cmd: "/usr/bin/dotnet MyApp.dll", ok: true})
		require.Equal(t, "dotnet", got)
		require.False(t, isAspire)
	})

	t.Run("empty command, no app port — stays unknown", func(t *testing.T) {
		got, isAspire := appRuntime("", 0, fakeResolver{cmd: "dotnet x", ok: true})
		require.Equal(t, "unknown", got)
		require.False(t, isAspire)
	})

	t.Run("empty command, resolver miss — stays unknown", func(t *testing.T) {
		got, isAspire := appRuntime("", 5467, fakeResolver{ok: false})
		require.Equal(t, "unknown", got)
		require.False(t, isAspire)
	})

	t.Run("nil resolver — stays unknown", func(t *testing.T) {
		got, isAspire := appRuntime("", 5467, nil)
		require.Equal(t, "unknown", got)
		require.False(t, isAspire)
	})

	t.Run("fallback command also unknown — stays unknown", func(t *testing.T) {
		got, isAspire := appRuntime("", 5467, fakeResolver{cmd: "./mystery-binary", ok: true})
		require.Equal(t, "unknown", got)
		require.False(t, isAspire)
	})
}

func TestAppRuntime_AspireDcpProxyIsDotnet(t *testing.T) {
	dcp := "/Users/me/.nuget/packages/aspire.hosting.orchestration.osx-arm64/13.3.5/tools/dcp run-controllers --kubeconfig /var/folders/x/y"
	// daprd reports no app command; app port listener is the Aspire DCP proxy.
	got, isAspire := appRuntime("", 5467, fakeResolver{cmd: dcp, ok: true})
	require.Equal(t, "dotnet", got)
	require.True(t, isAspire)
}

func TestAppRuntime_GenericFallbackStillWinsBeforeAspire(t *testing.T) {
	// A real go app listening directly on its app port must still resolve to "go",
	// never reaching the Aspire branch.
	got, isAspire := appRuntime("", 5467, fakeResolver{cmd: "go run ./cmd/app", ok: true})
	require.Equal(t, "go", got)
	require.False(t, isAspire)
}

func TestIsAspireProxy(t *testing.T) {
	require.True(t, isAspireProxy("/x/.nuget/packages/aspire.hosting.orchestration.osx-arm64/13.3.5/tools/dcp run-controllers --kubeconfig /v"))
	require.True(t, isAspireProxy("/some/path/dcp run-controllers --kubeconfig /v"))
	require.False(t, isAspireProxy("dotnet run"))
	require.False(t, isAspireProxy("/usr/local/bin/dcp version")) // dcp without run-controllers
	require.False(t, isAspireProxy(""))
}

// fakeTreeResolver models a process tree: the app-port listener plus a
// pid -> (parent pid, command) table for the daprd ancestry walk.
type fakeTreeResolver struct {
	listener string
	ppid     map[int]int
	cmd      map[int]string
}

func (f fakeTreeResolver) CommandForPort(int) (string, bool) { return f.listener, f.listener != "" }
func (f fakeTreeResolver) PIDForPort(int) (int, bool)        { return 0, false }
func (f fakeTreeResolver) ParentPID(pid int) (int, bool) {
	p, ok := f.ppid[pid]
	return p, ok
}
func (f fakeTreeResolver) ParentCommand(pid int) (string, bool) {
	p, ok := f.ppid[pid]
	if !ok {
		return "", false
	}
	c, ok := f.cmd[p]
	return c, ok
}

func isAspireFor(t *testing.T, r appProcResolver) bool {
	t.Helper()
	svc := New(standaloneScan(stubSidecar(t, ""), 8080), &http.Client{Timeout: time.Second}).(*service)
	svc.procStart = func(int) (time.Time, bool) { return time.Time{}, false }
	svc.appProc = r
	items, err := svc.List(context.Background())
	require.NoError(t, err)
	require.Len(t, items, 1)
	return items[0].IsAspire
}

const dcpCmdLine = "/Users/x/.nuget/packages/aspire.hosting.orchestration/dcp run-controllers --kubeconfig k"

func TestIsAspireDaprdParentDCP(t *testing.T) {
	t.Run("daprd parent is DCP", func(t *testing.T) {
		require.True(t, isAspireFor(t, fakeTreeResolver{
			listener: "dotnet OrderService.dll",
			ppid:     map[int]int{200: 100},
			cmd:      map[int]string{100: dcpCmdLine},
		}))
	})
	t.Run("dapr CLI parent, DCP grandparent", func(t *testing.T) {
		require.True(t, isAspireFor(t, fakeTreeResolver{
			listener: "dotnet OrderService.dll",
			ppid:     map[int]int{200: 100, 100: 50},
			cmd:      map[int]string{100: "dapr run --app-id order", 50: dcpCmdLine},
		}))
	})
}

func TestIsAspireNotForPlainDaprRun(t *testing.T) {
	require.False(t, isAspireFor(t, fakeTreeResolver{
		listener: "dotnet OrderService.dll",
		ppid:     map[int]int{200: 100, 100: 50},
		cmd:      map[int]string{100: "dapr run --app-id order", 50: "-zsh"},
	}))
}
