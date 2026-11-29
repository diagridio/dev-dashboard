package discovery

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/diagridio/dev-dashboard/pkg/addrmap"
	"github.com/diagridio/dev-dashboard/pkg/containerruntime"
)

const (
	composeScanTimeout = 3 * time.Second
	// composeCacheTTL keeps 1s SPA polling from causing exec storms.
	composeCacheTTL = 2 * time.Second
)

// ComposeProject is the host-reachable view of one compose project.
type ComposeProject struct {
	// Mounts maps container destination -> host source, merged across the
	// project's daprd sidecars (first destination wins). Used for SQLite
	// connection-path translation.
	Mounts map[string]string
}

// ComposeEnv is the compose network/mount context from the last scan. The
// reconciler uses it to translate store addresses to host-reachable ones.
type ComposeEnv struct {
	Projects map[string]ComposeProject
	// PathProject maps each host resource/config dir found on a sidecar to its
	// compose project name.
	PathProject map[string]string
	// Addrs maps in-network host:port pairs to host-reachable ones for every
	// compose container of the scan. Nil when the scan saw no containers.
	Addrs *addrmap.Table
}

// ProjectForPath returns the compose project owning p (p equal to, or nested
// under, one of the scanned host resource dirs).
func (e ComposeEnv) ProjectForPath(p string) (string, bool) {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	for dir, proj := range e.PathProject {
		d, err := filepath.Abs(dir)
		if err != nil {
			d = dir
		}
		if abs == d {
			return proj, true
		}
		rel, err := filepath.Rel(d, abs)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return proj, true
		}
	}
	return "", false
}

// ComposeSource discovers Dapr sidecars running in compose-managed containers.
// A nil runner (no docker/podman) degrades to an empty, error-free scan.
type ComposeSource struct {
	run   containerruntime.Runner
	clock func() time.Time // injectable for cache tests

	mu      sync.Mutex
	last    time.Time
	results []ScanResult
	env     ComposeEnv
	lastErr error
}

func NewComposeSource(run containerruntime.Runner) *ComposeSource {
	return &ComposeSource{run: run, clock: time.Now}
}

// Scanner returns the compose scan as a discovery.Scanner.
func (s *ComposeSource) Scanner() Scanner { return s.scan }

// Env returns the compose endpoint/mount context from the last successful scan.
func (s *ComposeSource) Env() ComposeEnv {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.env
}

func (s *ComposeSource) scan() ([]ScanResult, error) {
	if s.run == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.last.IsZero() && s.clock().Sub(s.last) < composeCacheTTL {
		return s.results, s.lastErr
	}
	results, env, err := s.scanOnce()
	s.last = s.clock()
	s.results, s.lastErr = results, err
	if err == nil {
		s.env = env
	}
	return results, err
}

func (s *ComposeSource) scanOnce() ([]ScanResult, ComposeEnv, error) {
	ctx, cancel := context.WithTimeout(context.Background(), composeScanTimeout)
	defer cancel()
	env := ComposeEnv{Projects: map[string]ComposeProject{}, PathProject: map[string]string{}}

	out, err := s.run.Run(ctx, "ps", "-aq", "--filter", "label="+labelComposeProject)
	if err != nil {
		return nil, env, fmt.Errorf("compose ps: %w", err)
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return nil, env, nil
	}
	raw, err := s.run.Run(ctx, append([]string{"inspect"}, ids...)...)
	if err != nil {
		return nil, env, fmt.Errorf("compose inspect: %w", err)
	}
	containers, err := parseComposeContainers(raw)
	if err != nil {
		return nil, env, fmt.Errorf("compose inspect parse: %w", err)
	}

	// Index every container's published ports and network namespace; index by
	// project/service for app pairing.
	byProjSvc := map[string]composeContainer{}
	table := make([]addrmap.Container, 0, len(containers))
	for _, c := range containers {
		byProjSvc[c.Project+"/"+c.Service] = c
		if _, ok := env.Projects[c.Project]; !ok {
			env.Projects[c.Project] = ComposeProject{Mounts: map[string]string{}}
		}
		table = append(table, addrmap.Container{
			ID: c.ID, Name: c.Name, Group: c.Project, Service: c.Service,
			Aliases: c.Aliases, Ports: c.Ports, NetworkMode: c.NetworkMode,
		})
	}
	env.Addrs = addrmap.NewTable(table)

	var results []ScanResult
	for _, c := range containers {
		args, ok := parseDaprdArgs(c.Argv)
		if !ok || args.AppID == "" {
			continue
		}
		// daprd may share another container's network namespace (the Dapr
		// docs layout); its ports are then published on that container.
		self := addrmap.Container{ID: c.ID, Name: c.Name, Group: c.Project, Service: c.Service,
			Ports: c.Ports, NetworkMode: c.NetworkMode}
		owner := env.Addrs.Owner(self)
		r := ScanResult{
			AppID:              args.AppID,
			HTTPPort:           hostPort(owner, c, args.HTTPPort),
			GRPCPort:           hostPort(owner, c, args.GRPCPort),
			AppPort:            args.AppPort,
			Created:            c.StartedAt,
			Command:            strings.Join(c.Argv, " "),
			AppProtocol:        args.AppProtocol,
			Source:             SourceCompose,
			ComposeProject:     c.Project,
			ComposeService:     c.Service,
			DaprdContainerID:   c.ID,
			DaprdContainerName: c.Name,
			DaprdStatus:        composeStatus(c.Running),
		}
		if c.Running {
			r.DaprdStartedAt = c.StartedAt
		}
		r.SidecarReachable = r.HTTPPort != 0
		if !r.SidecarReachable && c.Running {
			r.SidecarHint = fmt.Sprintf("daprd's HTTP port %d isn't published to the host; publish port %d on the %q service",
				args.HTTPPort, args.HTTPPort, ownerService(owner))
		}
		if args.ResourcesPath != "" {
			if host, ok := TranslateMountPath(c.Mounts, args.ResourcesPath); ok {
				r.ResourcePaths = []string{host}
				env.PathProject[host] = c.Project
			}
		}
		if args.ConfigPath != "" {
			if host, ok := TranslateMountPath(c.Mounts, args.ConfigPath); ok {
				r.ConfigPath = host
				env.PathProject[filepath.Dir(host)] = c.Project
			}
		}
		// Merge the sidecar's bind mounts into the project mount table.
		proj := env.Projects[c.Project]
		for dest, src := range c.Mounts {
			if _, exists := proj.Mounts[dest]; !exists {
				proj.Mounts[dest] = src
			}
		}
		env.Projects[c.Project] = proj
		// Pair the app container: same project, service named by
		// -app-channel-address (fallback: the app id).
		appSvc := args.AppChannelAddress
		inNamespace := isLoopbackHost(appSvc)
		if appSvc == "" {
			appSvc = args.AppID
		}
		app, ok := byProjSvc[c.Project+"/"+appSvc]
		if inNamespace && owner.ID != c.ID {
			app, ok = byProjSvc[c.Project+"/"+owner.Service]
		}
		if !ok {
			// App-joins-daprd layout: the app runs in daprd's namespace.
			for _, o := range containers {
				oc := addrmap.Container{ID: o.ID, Name: o.Name, Group: o.Project, Service: o.Service,
					Ports: o.Ports, NetworkMode: o.NetworkMode}
				if o.ID != c.ID && o.Project == c.Project && env.Addrs.Owner(oc).ID == c.ID {
					app, ok = o, true
					break
				}
			}
		}
		if args.AppPort != 0 {
			host := args.AppChannelAddress
			if isLoopbackHost(host) {
				host = ownerService(owner)
			}
			if addr, err := env.Addrs.Resolve(c.Project, net.JoinHostPort(host, strconv.Itoa(args.AppPort))); err == nil {
				r.AppAddr = addr
			}
		}
		if ok {
			r.AppContainerID = app.ID
			r.AppContainerName = app.Name
			r.AppImage = app.Image
			r.AppRuntime = composeAppRuntime(app)
			r.AppStatus = composeStatus(app.Running)
			if app.Running {
				r.AppStartedAt = app.StartedAt
			}
		}
		results = append(results, r)
	}
	return results, env, nil
}

// composeStatus maps a container's running state to the per-target status
// string ("running"/"stopped").
func composeStatus(running bool) string {
	if running {
		return StatusRunning
	}
	return StatusStopped
}

// ownerService names a container for hints and lookups: its compose service.
func ownerService(c addrmap.Container) string {
	if c.Service != "" {
		return c.Service
	}
	return c.Name
}

// isLoopbackHost reports whether a daprd -app-channel-address is empty or
// loopback, i.e. the app runs in daprd's own network namespace.
func isLoopbackHost(h string) bool {
	switch h {
	case "", "localhost", "127.0.0.1", "::1", "[::1]", "0.0.0.0":
		return true
	}
	return false
}

// hostPort returns the published host port for a daprd container port: the
// namespace owner's mapping, else daprd's own (app-joins-daprd layout).
func hostPort(owner addrmap.Container, c composeContainer, port int) int {
	if hp, ok := owner.Ports[port]; ok {
		return hp
	}
	return c.Ports[port]
}
