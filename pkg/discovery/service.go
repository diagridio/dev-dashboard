package discovery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"
)

var ErrNotFound = errors.New("app not found")

const (
	SourceStandalone = "standalone"
	SourceCompose    = "compose"
	// SourceAspire marks apps injected via the DEVDASHBOARD_APP_* env
	// contract (aspire mode, or mode-unset with the contract present).
	SourceAspire = "aspire"
	// SourceTestcontainers marks daprd sidecars run by Testcontainers
	// (org.testcontainers=true label), e.g. dapr-spring-boot-starter-test.
	SourceTestcontainers = "testcontainers"
)

func logger() *slog.Logger { return slog.Default().With("component", "discovery") }

type Scanner func() ([]ScanResult, error)

type ScanResult struct {
	AppID         string
	HTTPPort      int
	GRPCPort      int
	AppPort       int
	DaprdPID      int
	CLIPID        int
	Created       time.Time
	RunTemplate   string
	ResourcePaths []string
	// DaprdResourcePaths are the resources paths a standalone daprd loads,
	// read from its own command line (--resources-path / --components-path,
	// else daprd's default ~/.dapr/components). Set only when the Dapr CLI
	// reports no ResourcePaths. Used for actor store matching only, never for
	// the store election or the State page.
	DaprdResourcePaths []string
	ConfigPath         string
	Command            string
	AppProtocol        string

	// Source is SourceStandalone (process table) or SourceCompose (containers).
	Source             string
	ComposeProject     string
	ComposeService     string
	DaprdContainerID   string
	DaprdContainerName string
	AppContainerID     string
	AppContainerName   string
	AppImage           string
	// AppRuntime is the compose scanner's language inference for the app
	// container ("" for other sources; possibly "unknown").
	AppRuntime string
	// SidecarReachable is false only for compose sidecars whose HTTP port is
	// not published to the host (metadata/health enrichment impossible).
	SidecarReachable bool
	// SidecarHint says why the sidecar isn't reachable, naming the port and
	// service to publish ("" when reachable or not a compose sidecar).
	SidecarHint string
	// AppAddr is host:port where the dashboard reaches the app's port
	// ("" = unknown).
	AppAddr string
	// AppAddrHint says why AppAddr is unknown, e.g. "port 8080 of app isn't
	// published" ("" when known or there is nothing to name).
	AppAddrHint string
	// ContractPrefix is "DEVDASHBOARD_APP_<i>" for contract apps, "" otherwise.
	ContractPrefix string
	// DaprGRPCDerived is true when DaprGRPCAddr was guessed from the HTTP base
	// URL (default port 50001) because the contract set no _DAPR_GRPC.
	DaprGRPCDerived bool

	// DaprHTTPBaseURL, when set (contract source: aspire or compose), replaces
	// http://127.0.0.1:<HTTPPort> as the daprd HTTP endpoint for health,
	// metadata, and workflow calls.
	DaprHTTPBaseURL string
	// DaprGRPCAddr is the contract-supplied or derived from DaprHTTPBaseURL daprd gRPC endpoint (host:port).
	DaprGRPCAddr string
	// DaprGRPCTLS asks for TLS on that gRPC endpoint (contract apps only).
	DaprGRPCTLS bool
	// Namespace and Label come from the Aspire env contract ("" for other
	// sources). Label is the orchestrator's display name for the app.
	Namespace string
	Label     string

	// TestcontainersSession groups one Testcontainers run's containers
	// (org.testcontainers.sessionId label; "" for other sources).
	TestcontainersSession string

	// Per-target lifecycle status ("" = unknown; compose scanner and standalone enrichment set these).
	AppStatus      string
	DaprdStatus    string
	AppStartedAt   time.Time
	DaprdStartedAt time.Time
}

// Key returns the routing identity for this scan result. Compose sidecars can
// share one -app-id (scaled instances), so they key by container name — the
// app container when paired, else the daprd container; everything else keys
// by AppID. Container names are unique per host, so keys are unique whenever
// a container name is available.
func (r ScanResult) Key() string {
	if r.Source == SourceCompose {
		if r.AppContainerName != "" {
			return r.AppContainerName
		}
		if r.DaprdContainerName != "" {
			return r.DaprdContainerName
		}
	}
	if r.Source == SourceTestcontainers && r.DaprdContainerName != "" {
		return r.DaprdContainerName
	}
	return r.AppID
}

type Service interface {
	List(ctx context.Context) ([]Instance, error)
	// Get resolves key as an InstanceKey first, then as an AppID (first match).
	Get(ctx context.Context, key string) (Instance, error)
}

type service struct {
	scan       Scanner
	client     *http.Client
	appProc    appProcResolver
	stdoutFile func(pid int) string
	procStart  func(pid int) (time.Time, bool)
	pidAlive   func(pid int) bool
	portOpen   func(port int) bool
	// addrOpen probes host:port reachability (contract apps, in-network).
	addrOpen func(addr string) bool

	// dcpCache memoises daprdUnderDCP per daprd process (see appproc.go).
	dcpMu    sync.Mutex
	dcpCache map[dcpKey]bool
}

func New(scan Scanner, client *http.Client) Service {
	return &service{scan: scan, client: client, appProc: gopsutilResolver{}, stdoutFile: lsofStdoutFile,
		procStart: gopsutilProcStart, pidAlive: gopsutilPidAlive, portOpen: tcpPortOpen, addrOpen: tcpAddrOpen}
}

// procStartTime resolves a process's start time, returning false if the resolver is nil or pid is 0.
func (s *service) procStartTime(pid int) (time.Time, bool) {
	if s.procStart == nil || pid == 0 {
		return time.Time{}, false
	}
	return s.procStart(pid)
}

// appAlive reports whether pid is a live process. A nil resolver (bare test
// fixtures) preserves the historical assume-alive behavior.
func (s *service) appAlive(pid int) bool {
	if s.pidAlive == nil {
		return true
	}
	return s.pidAlive(pid)
}

const enrichWorkers = 8

func (s *service) List(ctx context.Context) ([]Instance, error) {
	results, err := s.scan()
	if err != nil {
		logger().Error("app scan failed", "err", err)
		return nil, err
	}
	out := make([]Instance, len(results))
	sem := make(chan struct{}, enrichWorkers)
	var wg sync.WaitGroup
	for i, r := range results {
		wg.Add(1)
		go func(idx int, sr ScanResult) {
			defer wg.Done()
			sem <- struct{}{}
			out[idx] = s.enrich(ctx, sr)
			<-sem
		}(i, r)
	}
	wg.Wait()
	seen := make(map[int]bool, len(results))
	for _, r := range results {
		seen[r.DaprdPID] = true
	}
	s.pruneDCPCache(seen)
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].AppID != out[b].AppID {
			return out[a].AppID < out[b].AppID
		}
		return out[a].InstanceKey < out[b].InstanceKey
	})
	logger().Info("discovered Dapr apps", "count", len(out))
	return out, nil
}

// Get resolves key as an instance key first (container name for compose
// apps), then as an app id. The app-id fallback keeps legacy links working —
// e.g. workflow pages, which only know the daprd app id — and resolves
// duplicates to the first instance in scan order.
func (s *service) Get(ctx context.Context, key string) (Instance, error) {
	results, err := s.scan()
	if err != nil {
		logger().Error("app scan failed", "err", err)
		return Instance{}, err
	}
	for _, r := range results {
		if r.Key() == key {
			return s.enrich(ctx, r), nil
		}
	}
	for _, r := range results {
		if r.AppID == key {
			return s.enrich(ctx, r), nil
		}
	}
	return Instance{}, fmt.Errorf("%w: %s", ErrNotFound, key)
}

func (s *service) enrich(ctx context.Context, r ScanResult) Instance {
	in := Instance{
		AppID: r.AppID, InstanceKey: r.Key(), HTTPPort: r.HTTPPort, GRPCPort: r.GRPCPort, AppPort: r.AppPort,
		DaprdPID: r.DaprdPID, CLIPID: r.CLIPID, RunTemplate: r.RunTemplate,
		ResourcePaths: r.ResourcePaths, DaprdResourcePaths: r.DaprdResourcePaths, ConfigPath: r.ConfigPath, Command: r.Command,
		AppProtocol: r.AppProtocol,
		Age:         humanAge(r.Created),
		Runtime:     InferRuntime(r.Command), Health: HealthUnknown,
		Source: r.Source, ComposeProject: r.ComposeProject, ComposeService: r.ComposeService,
		DaprdContainerID: r.DaprdContainerID, DaprdContainerName: r.DaprdContainerName,
		AppContainerID: r.AppContainerID, AppContainerName: r.AppContainerName,
		SidecarReachable: r.SidecarReachable, SidecarHint: r.SidecarHint, AppAddr: r.AppAddr, AppAddrHint: r.AppAddrHint, ContractPrefix: r.ContractPrefix, DaprGRPCDerived: r.DaprGRPCDerived,
		AppStatus: r.AppStatus, DaprdStatus: r.DaprdStatus,
		DaprHTTPBaseURL: r.DaprHTTPBaseURL, DaprGRPCAddr: r.DaprGRPCAddr, DaprGRPCTLS: r.DaprGRPCTLS, Namespace: r.Namespace, Label: r.Label,
		TestcontainersSession: r.TestcontainersSession,
	}
	// A zero Created (e.g. a compose container created but never started)
	// would otherwise render as "00:00:00".
	if !r.Created.IsZero() {
		in.Created = r.Created.Local().Format("15:04:05")
	}
	if !r.AppStartedAt.IsZero() && r.AppStatus != StatusStopped {
		in.AppStartedAt = r.AppStartedAt.UTC().Format(time.RFC3339)
	}
	if !r.DaprdStartedAt.IsZero() && r.DaprdStatus != StatusStopped {
		in.DaprdStartedAt = r.DaprdStartedAt.UTC().Format(time.RFC3339)
	}
	if in.Source == "" { // scanners predating the field (and bare test fixtures)
		in.Source = SourceStandalone
		in.SidecarReachable = true
	}
	if in.Source == SourceAspire {
		in.IsAspire = true
	}
	if in.Source == SourceStandalone && in.AppAddr == "" && in.AppPort > 0 {
		in.AppAddr = net.JoinHostPort("127.0.0.1", strconv.Itoa(in.AppPort))
	}
	if in.Source == SourceStandalone {
		in.DaprdStatus = StatusRunning // the process scan saw daprd alive
		if in.DaprdStartedAt == "" {
			if t, ok := s.procStartTime(r.DaprdPID); ok {
				in.DaprdStartedAt = t.UTC().Format(time.RFC3339)
			} else if !r.Created.IsZero() {
				in.DaprdStartedAt = r.Created.UTC().Format(time.RFC3339)
			}
		}
	}
	if in.Source == SourceCompose && in.Runtime == "unknown" {
		// Prefer the scanner's signal chain (argv → env → image → build
		// context); fall back to image inference for scan results that
		// predate AppRuntime (test fixtures).
		in.Runtime = r.AppRuntime
		if in.Runtime == "" || in.Runtime == "unknown" {
			in.Runtime = InferRuntimeFromImage(r.AppImage)
		}
	}
	if in.Source == SourceTestcontainers {
		// The app is a host process reached via host.testcontainers.internal:
		// probe the app port for liveness and infer the runtime from its
		// listener's command (metadata carries no app command here).
		if in.AppPort != 0 && s.portOpen != nil {
			if s.portOpen(in.AppPort) {
				in.AppStatus = StatusRunning
			} else {
				in.AppStatus = StatusStopped
			}
		}
		if in.Runtime == "unknown" && s.appProc != nil && in.AppPort != 0 {
			if cmd, ok := s.appProc.CommandForPort(in.AppPort); ok {
				if rt := InferRuntime(cmd); rt != "unknown" {
					in.Runtime = rt
				}
			}
		}
	}
	// An unreachable sidecar (compose, HTTP port unpublished) cannot answer
	// health or metadata — skip both probes instead of burning their timeouts.
	if !in.SidecarReachable {
		return in
	}
	base := sidecarBaseURL(r.DaprHTTPBaseURL, r.HTTPPort)
	in.Health = CheckHealth(ctx, s.client, base)
	md, err := FetchMetadata(ctx, s.client, base)
	if err != nil {
		in.MetadataOK = false
		logger().Warn("app metadata unavailable", "appID", r.AppID, "httpPort", r.HTTPPort, "err", err)
		// A contract-declared compose sidecar (only the contract scanner sets
		// DaprHTTPBaseURL) that answers neither health nor metadata is
		// unreachable from this container. The scanner sets true again on the
		// next poll, so it recovers without a restart.
		if in.Source == SourceCompose && r.DaprHTTPBaseURL != "" && in.Health != HealthHealthy {
			in.SidecarReachable = false
		}
		return in
	}
	in.MetadataOK = true
	in.RuntimeVersion = md.RuntimeVersion
	in.MetadataAppID = md.ID
	in.AppPID = md.AppPID
	in.Actors = md.Actors
	in.Subscriptions = md.Subscriptions
	in.Components = md.Components
	in.Resiliencies = md.Resiliencies
	in.HTTPEndpoints = md.HTTPEndpoints
	in.EnabledFeatures = md.EnabledFeatures
	in.Placement = md.Placement
	in.ActorRuntimeStatus = md.RuntimeStatus
	in.ActorHostReady = md.HostReady
	if md.AppProtocol != "" {
		in.AppProtocol = md.AppProtocol
	}
	if in.Source == SourceStandalone {
		switch {
		case in.AppPID != 0:
			if s.appAlive(in.AppPID) {
				in.AppStatus = StatusRunning
				if t, ok := s.procStartTime(in.AppPID); ok {
					in.AppStartedAt = t.UTC().Format(time.RFC3339)
				}
			} else {
				// Stale metadata: daprd still reports a PID that has exited.
				in.AppStatus = StatusStopped
				in.AppPID = 0
				in.AppStartedAt = ""
			}
		case in.AppPort != 0 && s.portOpen != nil:
			if s.portOpen(in.AppPort) {
				in.AppStatus = StatusRunning
			} else {
				in.AppStatus = StatusStopped
			}
		}
	}
	if in.Source == SourceCompose {
		// Container apps: metadata Extended fields (PIDs, commands, log paths)
		// describe the container's own view; process probing and file log
		// sources don't apply. Logs stream from the container runtime instead.
		if md.RunTemplate != "" {
			in.RunTemplate = md.RunTemplate
		}
		if r.DaprHTTPBaseURL != "" {
			// Contract-declared (compose container posture): no container
			// runtime, so the app's status comes from what the network shows.
			if md.AppPort > 0 {
				in.AppPort = md.AppPort
			}
			in.AppStatus = s.contractAppStatus(r.DaprHTTPBaseURL, md)
			// A contract _APP_ADDR (copied from the scan) always wins; else
			// derive the in-network address from the sidecar's app channel.
			if in.AppAddr == "" {
				in.AppAddr = contractAppProbeAddr(r.DaprHTTPBaseURL, md.AppChannelAddress, md.AppPort)
			}
		}
		return in
	}
	if in.Source == SourceAspire {
		// Env-contract apps are containers/executables managed by Aspire:
		// host PIDs, stdout files, and orphan semantics don't apply.
		if md.RunTemplate != "" {
			in.RunTemplate = md.RunTemplate
		}
		if r.DaprHTTPBaseURL != "" {
			// Same network-observed app status as compose contract apps. With
			// Aspire, daprd usually runs on the host and the dashboard reaches
			// it via host.docker.internal; a loopback app channel then resolves
			// to that same host, where the app listens.
			if md.AppPort > 0 {
				in.AppPort = md.AppPort
			}
			in.AppStatus = s.contractAppStatus(r.DaprHTTPBaseURL, md)
		}
		return in
	}
	if in.Source == SourceTestcontainers {
		// Container sidecar + host app: metadata Extended PIDs/log paths
		// describe the container's own view; daprd logs stream from the
		// container runtime, and the app's stdout belongs to the test process.
		// The app PID comes from the host's app-port listener instead
		// (metadata's appPID, if any, is container-scoped and was just
		// copied over it — override).
		in.AppPID = 0
		if in.AppStatus == StatusRunning && s.appProc != nil && in.AppPort != 0 {
			if pid, ok := s.appProc.PIDForPort(in.AppPort); ok {
				in.AppPID = pid
				if t, ok := s.procStartTime(pid); ok {
					in.AppStartedAt = t.UTC().Format(time.RFC3339)
				}
			}
		}
		if md.RunTemplate != "" {
			in.RunTemplate = md.RunTemplate
		}
		return in
	}
	if md.CLIPID != 0 {
		in.CLIPID = md.CLIPID
	}
	// The CLI PID in metadata is written once at launch and survives the
	// CLI's death; a dead CLI must not mask an orphan or receive signals.
	if in.CLIPID != 0 && !s.appAlive(in.CLIPID) {
		in.CLIPID = 0
	}
	if md.AppCommand != "" {
		in.Command = md.AppCommand
	}
	in.Runtime, in.IsAspire = appRuntime(in.Command, in.AppPort, s.appProc)
	if !in.IsAspire && in.Source == SourceStandalone && s.daprdUnderDCPCached(in.DaprdPID) {
		in.IsAspire = true
	}
	// Orphan: nothing supervises this daprd and its app is gone. Aspire is
	// excluded — its daprd legitimately lacks CLI metadata.
	in.SidecarOrphaned = !in.IsAspire && in.CLIPID == 0 && in.AppStatus == StatusStopped
	if md.AppLogPath != "" {
		in.AppLogPath, in.AppLogFormat = md.AppLogPath, logFormatPlain
	}
	if md.DaprdLogPath != "" {
		in.DaprdLogPath, in.DaprdLogFormat = md.DaprdLogPath, logFormatPlain
	}
	s.resolveLogSources(&in)
	if md.RunTemplate != "" {
		in.RunTemplate = md.RunTemplate
	}
	return in
}

// resolveLogSources fills in AppLogPath/DaprdLogPath (and their formats) when the
// sidecar's metadata reported none. Aspire apps get their logs from the DCP
// session dir; standalone `dapr run` gets them from the process's stdout when it
// is a regular file (i.e. redirected to a file rather than a terminal).
func (s *service) resolveLogSources(in *Instance) {
	if in.DaprdLogPath != "" && in.AppLogPath != "" {
		return
	}

	// Aspire: locate the DCP session dir from the app-port listener command.
	if in.IsAspire && s.appProc != nil && in.AppPort != 0 {
		if cmd, ok := s.appProc.CommandForPort(in.AppPort); ok {
			if dir, ok := dcpSessionDir(cmd); ok {
				daprdPath, appPath := resolveDCPLogs(dir, in.AppID)
				if in.DaprdLogPath == "" && daprdPath != "" {
					in.DaprdLogPath, in.DaprdLogFormat = daprdPath, logFormatDCP
				}
				if in.AppLogPath == "" && appPath != "" {
					in.AppLogPath, in.AppLogFormat = appPath, logFormatDCP
				}
			}
		}
	}

	// Standalone dapr run: stdout is tailable only if redirected to a regular file.
	// Skip entirely for Aspire apps — fds are pipes so lsof always returns "".
	if s.stdoutFile == nil || in.IsAspire {
		return
	}
	if in.DaprdLogPath == "" && in.DaprdPID != 0 {
		if p := s.stdoutFile(in.DaprdPID); p != "" {
			in.DaprdLogPath, in.DaprdLogFormat = p, logFormatPlain
		}
	}
	if in.AppLogPath == "" && in.AppPID != 0 {
		if p := s.stdoutFile(in.AppPID); p != "" {
			in.AppLogPath, in.AppLogFormat = p, logFormatPlain
		}
	}
}

func humanAge(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 { // clock skew can make Created appear in the future
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}
