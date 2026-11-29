package discovery

import (
	"fmt"
	"net"
	"strings"
	"time"

	gnet "github.com/shirou/gopsutil/net"
	gproc "github.com/shirou/gopsutil/process"
)

// appProcResolver resolves the local process listening on a TCP port. It
// isolates the OS-level lookup so it can be faked in tests.
type appProcResolver interface {
	CommandForPort(port int) (string, bool)
	// PIDForPort returns the PID of the port's LISTEN process.
	PIDForPort(port int) (int, bool)
	// ParentPID returns the PID of pid's parent process.
	ParentPID(pid int) (int, bool)
	// CommandForPID returns the command line of process pid.
	CommandForPID(pid int) (string, bool)
}

// isAspireProxy reports whether cmd is the .NET Aspire Developer Control Plane
// (DCP) proxy. Aspire fronts every app process with this proxy, so when daprd's
// --app-port points at it, the app is Aspire-managed (and .NET-hosted).
func isAspireProxy(cmd string) bool {
	c := strings.ToLower(cmd)
	return strings.Contains(c, "aspire.hosting.orchestration") ||
		(strings.Contains(c, "dcp") && strings.Contains(c, "run-controllers"))
}

// appRuntime determines an app's runtime and whether it is Aspire-managed. It
// first tries InferRuntime on the daprd-reported command; if that is "unknown"
// (e.g. the app was launched outside dapr-run, as with .NET Aspire, so daprd
// carries no app command) it falls back to inspecting the process listening on
// the app port. isAspire is true only when that listener is the Aspire DCP proxy.
func appRuntime(command string, appPort int, r appProcResolver) (runtime string, isAspire bool) {
	rt := InferRuntime(command)
	if rt != "unknown" || appPort == 0 || r == nil {
		return rt, false
	}
	cmd, ok := r.CommandForPort(appPort)
	if !ok {
		return rt, false
	}
	if rt2 := InferRuntime(cmd); rt2 != "unknown" {
		return rt2, false
	}
	// .NET Aspire fronts apps with the DCP proxy, so the app-port listener is
	// dcp, not the app itself. Treat that as a .NET (Aspire-hosted) app.
	if isAspireProxy(cmd) {
		return "dotnet", true
	}
	return rt, false
}

// daprdUnderDCP reports whether daprd's parent, or its grandparent, is the
// Aspire DCP. The CommunityToolkit Dapr integration has DCP start the `dapr`
// CLI, which starts daprd, so DCP is usually the grandparent; a plain
// `dapr run` from a terminal has a shell there instead. This recognises Aspire
// apps with a fixed port, which have no DCP proxy on the app port.
func daprdUnderDCP(daprdPID int, r appProcResolver) bool {
	if r == nil || daprdPID == 0 {
		return false
	}
	parent, ok := r.ParentPID(daprdPID)
	if !ok || parent == 0 {
		return false
	}
	if cmd, ok := r.CommandForPID(parent); ok && isAspireProxy(cmd) {
		return true
	}
	grandparent, ok := r.ParentPID(parent)
	if !ok || grandparent == 0 {
		return false
	}
	cmd, ok := r.CommandForPID(grandparent)
	return ok && isAspireProxy(cmd)
}

// dcpKey identifies one daprd process for its lifetime: the start time stops a
// reused PID from inheriting the previous process's classification.
type dcpKey struct {
	pid   int
	start time.Time
}

// daprdUnderDCPCached memoises daprdUnderDCP per daprd process. A process's
// ancestry does not change while it runs, and each lookup can fork `ps`. It
// does not cache when the start time is unknown (a reused PID could not be
// told apart).
func (s *service) daprdUnderDCPCached(pid int) bool {
	start, ok := s.procStartTime(pid)
	if !ok {
		return daprdUnderDCP(pid, s.appProc)
	}
	k := dcpKey{pid, start}
	s.dcpMu.Lock()
	v, hit := s.dcpCache[k]
	s.dcpMu.Unlock()
	if hit {
		return v
	}
	v = daprdUnderDCP(pid, s.appProc)
	s.dcpMu.Lock()
	if s.dcpCache == nil {
		s.dcpCache = map[dcpKey]bool{}
	}
	s.dcpCache[k] = v
	s.dcpMu.Unlock()
	return v
}

// pruneDCPCache drops entries for daprd PIDs that were not in the latest scan.
func (s *service) pruneDCPCache(seen map[int]bool) {
	s.dcpMu.Lock()
	defer s.dcpMu.Unlock()
	for k := range s.dcpCache {
		if !seen[k.pid] {
			delete(s.dcpCache, k)
		}
	}
}

// gopsutilResolver is the default appProcResolver, backed by gopsutil.
//
// NOTE (verify on macOS): net.Connections may require elevated privileges on
// some platforms. On failure CommandForPort returns ("", false), so the runtime
// simply stays "unknown" — never worse than before this fallback existed.
type gopsutilResolver struct{}

func (gopsutilResolver) CommandForPort(port int) (string, bool) {
	conns, err := gnet.Connections("inet")
	if err != nil {
		return "", false
	}
	for _, c := range conns {
		if c.Status == "LISTEN" && int(c.Laddr.Port) == port && c.Pid != 0 {
			p, err := gproc.NewProcess(c.Pid)
			if err != nil {
				continue
			}
			cmd, err := p.Cmdline()
			if err != nil || cmd == "" {
				continue
			}
			return cmd, true
		}
	}
	return "", false
}

func (gopsutilResolver) PIDForPort(port int) (int, bool) {
	conns, err := gnet.Connections("inet")
	if err != nil {
		return 0, false
	}
	for _, c := range conns {
		if c.Status == "LISTEN" && int(c.Laddr.Port) == port && c.Pid != 0 {
			return int(c.Pid), true
		}
	}
	return 0, false
}

func (gopsutilResolver) ParentPID(pid int) (int, bool) {
	p, err := gproc.NewProcess(int32(pid))
	if err != nil {
		return 0, false
	}
	pp, err := p.Ppid()
	if err != nil || pp == 0 {
		return 0, false
	}
	return int(pp), true
}

func (gopsutilResolver) CommandForPID(pid int) (string, bool) {
	p, err := gproc.NewProcess(int32(pid))
	if err != nil {
		return "", false
	}
	cmd, err := p.Cmdline()
	if err != nil || cmd == "" {
		return "", false
	}
	return cmd, true
}

// gopsutilProcStart resolves a process's start time from its PID.
func gopsutilProcStart(pid int) (time.Time, bool) {
	p, err := gproc.NewProcess(int32(pid))
	if err != nil {
		return time.Time{}, false
	}
	ms, err := p.CreateTime() // milliseconds since epoch
	if err != nil || ms <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(ms), true
}

// gopsutilPidAlive reports whether pid exists in the process table.
func gopsutilPidAlive(pid int) bool {
	ok, err := gproc.PidExists(int32(pid))
	return err == nil && ok
}

// tcpPortOpen probes a loopback TCP port; a refused dial fails immediately,
// so the timeout only bites for half-open ports (absent on loopback).
// tcpAddrOpen reports whether host:port accepts a TCP connection.
func tcpAddrOpen(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func tcpPortOpen(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
