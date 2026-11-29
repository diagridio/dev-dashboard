// Package cmd wires the diagrid-dev-dashboard CLI.
package cmd

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/diagridio/dev-dashboard/pkg/containerruntime"
	"github.com/diagridio/dev-dashboard/pkg/controlplane"
	"github.com/diagridio/dev-dashboard/pkg/discovery"
	"github.com/diagridio/dev-dashboard/pkg/lifecycle"
	"github.com/diagridio/dev-dashboard/pkg/logging"
	"github.com/diagridio/dev-dashboard/pkg/metadata"
	"github.com/diagridio/dev-dashboard/pkg/resources"
	"github.com/diagridio/dev-dashboard/pkg/server"
	"github.com/diagridio/dev-dashboard/pkg/statestore"
	"github.com/diagridio/dev-dashboard/pkg/updatecheck"
	"github.com/diagridio/dev-dashboard/pkg/version"
	"github.com/diagridio/dev-dashboard/web"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

// NewRootCmd builds the root command (default action = serve).
func NewRootCmd() *cobra.Command {
	var (
		port       int
		bind       string
		modeFlag   string
		basePath   string
		noOpen     bool
		stateStore string
		namespace  string
		verbose    bool

		noPromotion        bool
		resourcesCollapsed bool
	)
	info := version.Get()
	c := &cobra.Command{
		Use:           "diagrid-dev-dashboard",
		Short:         "Local dashboard for Dapr apps, workflows, and sidecars",
		Version:       info.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			mode, err := resolveMode(modeFlag, os.Getenv)
			if err != nil {
				return err
			}
			inCtr := inContainer(os.Getenv, fileExists)
			posture := containerPosture(mode, os.Getenv, inCtr)
			settings, err := resolveServeSettings(posture, cmd.Flags().Changed, port, bind, stateStore, namespace, noPromotion, resourcesCollapsed, os.Getenv)
			if err != nil {
				return err
			}
			notice := postureNotice(mode, posture, inCtr, os.Getenv)
			return runServe(cmd.Context(), mode, posture, aspireContainer(mode, inCtr), settings, basePath, noOpen, verbose, notice)
		},
	}
	c.SetVersionTemplate(fmt.Sprintf("diagrid-dev-dashboard {{.Version}} (commit %s, built %s)\n", info.Commit, info.Date))
	c.Flags().IntVar(&port, "port", 9090, "port to serve the dashboard on")
	c.Flags().StringVar(&bind, "bind", "127.0.0.1", "address to bind (container posture defaults to 0.0.0.0); binding a non-loopback address outside container posture leaves the loopback Host guard in place, which rejects remote clients")
	c.Flags().StringVar(&modeFlag, "mode", "", `discovery filter: "dapr-run", "compose", "test-containers", or "aspire" show only that source's resources ("aspire" and "compose" also switch to container posture when the DEVDASHBOARD_APP_* contract is present; compose only inside a container); unset scans every source`)
	c.Flags().StringVar(&basePath, "base-path", "", "optional base path (e.g. /dashboard)")
	c.Flags().BoolVar(&noOpen, "no-open", false, "do not open the browser on start")
	c.Flags().StringVar(&stateStore, "statestore", "", "path to a state-store component YAML (overrides auto-detect)")
	c.Flags().StringVar(&namespace, "namespace", "default", "Dapr namespace for workflow keys")
	c.Flags().BoolVar(&verbose, "verbose", false, "enable diagnostic logging to stderr")
	c.Flags().BoolVar(&noPromotion, "no-promotion", false, "hide the promotion banner (env DEVDASHBOARD_NO_PROMOTION=true)")
	c.Flags().BoolVar(&resourcesCollapsed, "resources-collapsed", false, "start with the Resources sidebar collapsed (env DEVDASHBOARD_RESOURCES_COLLAPSED=true)")
	c.AddCommand(newUpdateCmd())
	return c
}

// Execute runs the CLI.
func Execute() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return NewRootCmd().ExecuteContext(ctx)
}

func runServe(ctx context.Context, mode Mode, containerPosture, aspireCtr bool, settings serveSettings, basePath string, noOpen, verbose bool, postureNotice string) error {
	writeStartupLogo(os.Stdout)
	logger := logging.New(verbose)
	slog.SetDefault(logger)
	statestore.SetVerbose(verbose)

	// Fail fast on a mistyped override rather than silently using the real feed.
	newsFeed, err := resolveNewsFeed(os.Getenv(newsFeedEnv))
	if err != nil {
		return err
	}

	dist, err := web.DistFS()
	if err != nil {
		logger.Error("embedded UI failed to load", "err", err)
		return fmt.Errorf("load embedded UI: %w", err)
	}
	if err := metadata.Init(); err != nil {
		logger.Error("component metadata bundle failed to load", "err", err)
		return fmt.Errorf("init component metadata: %w", err)
	}
	addr := listenAddr(settings.Bind, settings.Port)
	if !containerPosture && !isLoopbackBind(settings.Bind) {
		logger.Warn("binding a non-loopback address without container posture; the loopback Host guard will reject remote clients (set --mode aspire or --mode compose with the DEVDASHBOARD_APP_* contract for container serving posture)", "bind", settings.Bind)
	}
	urlPath := ""
	if trimmed := trimSlash(basePath); trimmed != "" {
		urlPath = "/" + trimmed
	}
	displayHost := settings.Bind
	if displayHost == "0.0.0.0" || displayHost == "::" {
		displayHost = "localhost"
	}
	url := fmt.Sprintf("http://%s:%d%s/", displayHost, settings.Port, urlPath)

	// Container posture (aspire or compose) disables registry persistence entirely (no home
	// directory), so the "no home" warning is suppressed via QuietRegistry.
	home := ""
	if !containerPosture {
		home, err = os.UserHomeDir()
		if err != nil {
			// An empty home disables registry persistence in assembleOptions rather
			// than falling back to a CWD-relative registry path.
			logger.Warn("home directory unavailable; connection registry will not be persisted", "err", err)
			home = ""
		}
	}

	client := &http.Client{Timeout: 2 * time.Second}
	var (
		appsSvc       discovery.Service
		lifeMgr       lifecycle.Manager
		composeEnv    func() discovery.ComposeEnv
		tcEnv         func() discovery.TestcontainersEnv
		containerLogs func(context.Context, string) (<-chan string, error)
		updateCheck   updatecheck.Service
		caps          *server.Capabilities
		appNS         map[string]string
		extraRes      func() []resources.Resource
		tcFiles       func() []discovery.ExtractedFile
	)
	switch {
	case containerPosture:
		scan, err := discovery.NewContractScanner(os.Getenv, contractSource(mode))
		if err != nil {
			return err
		}
		appNS = contractNamespaces(scan)
		appsSvc = discovery.New(scan, client)
		caps = containerCapabilities(mode, settings.StateStore != "", scan)
	default:
		src := sourcesFor(mode, discovery.ContractPresent(os.Getenv))
		_, crtRunner := containerruntime.Detect()
		if src.NeedsRuntime && crtRunner == nil {
			return fmt.Errorf("--mode %s requires a container runtime: install docker or podman (or set DASH_CONTAINER_RUNTIME)", mode)
		}
		var scanners []discovery.Scanner
		if src.Standalone {
			scanners = append(scanners, discovery.StandaloneScanner())
		}
		if src.Compose {
			composeSrc := discovery.NewComposeSource(crtRunner)
			scanners = append(scanners, composeSrc.Scanner())
			composeEnv = composeSrc.Env
		}
		if src.Testcontainers {
			tcSrc := discovery.NewTestcontainersSource(crtRunner)
			scanners = append(scanners, tcSrc.Scanner())
			tcEnv = tcSrc.Env
			extraRes = tcExtraResources(tcSrc)
			tcFiles = tcSrc.Files
		}
		if src.AspireContract {
			as, err := discovery.NewContractScanner(os.Getenv, discovery.SourceAspire)
			if err != nil {
				return err
			}
			appNS = contractNamespaces(as)
			scanners = append(scanners, as)
		}
		lifeReg := lifecycle.NewRegistry()
		lifeProc := lifecycle.NewProcController()
		appsSvc = lifecycle.Overlay(
			discovery.New(discovery.Merge(scanners...), client), lifeReg, lifeProc)
		if src.AspireFilter {
			appsSvc = discovery.FilterAspire(appsSvc)
		}
		lifeMgr = lifecycle.New(appsSvc, lifeReg, crtRunner, lifeProc, lifecycle.NewStarter())
		if src.Compose || src.Testcontainers {
			containerLogs = containerLogStream(crtRunner)
		}
		updateCheck = updatecheck.New(&http.Client{Timeout: 5 * time.Second}, "https://api.github.com", "diagridio/dev-dashboard", version.Get().Version, time.Hour)
		c := server.FullCapabilities()
		c.Mode = string(mode)
		caps = &c
	}
	finalized := finalizeSecretReveal(*caps, settings.Bind)
	caps = &finalized
	displayed := applyDisplaySettings(*caps, settings)
	caps = &displayed
	if settings.NoPromotion {
		slog.Info("promotion banner disabled")
	}
	if settings.ResourcesCollapsed {
		slog.Info("Resources sidebar starts collapsed")
	}

	telemetry := telemetryEnabled(os.Getenv)
	opts, closers := assembleOptions(ctx, serveDeps{
		NewsFeed:            newsFeed,
		BasePath:            basePath,
		StateStorePath:      settings.StateStore,
		Namespace:           settings.Namespace,
		Apps:                appsSvc,
		Lifecycle:           lifeMgr,
		ControlPlane:        controlplane.New(cpSourcesFor(mode)),
		HomeDir:             home,
		HTTPClient:          &http.Client{Timeout: 10 * time.Second},
		ComposeEnv:          composeEnv,
		TestcontainersEnv:   tcEnv,
		ContainerLogs:       containerLogs,
		TelemetryEnabled:    telemetry,
		UpdateCheck:         updateCheck,
		AllowNonLoopback:    containerPosture,
		AllowedHosts:        settings.AllowedHosts,
		ListenPort:          settings.Port,
		Capabilities:        caps,
		ResourcesPaths:      settings.ResourcesPaths,
		QuietRegistry:       containerPosture,
		AppNamespaces:       appNS,
		ExtraResources:      extraRes,
		TestcontainersFiles: tcFiles,
		AspireContainer:     aspireCtr,
	}, dist)
	for _, close := range closers {
		close := close
		defer func() { _ = close() }()
	}

	srv := server.New(addr, opts)

	if updateCheck != nil {
		check := maybeAnnounceUpdate(ctx, updateCheck, version.Get().Version)
		interactive := isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd())
		maybeOfferUpdate(ctx, check, os.Stdin, os.Stdout, interactive, selfUpdateAndRestart)
	}
	// Bind before announcing the server or opening the browser, so a taken port
	// fails with advice instead of a "starting" banner. This comes after the
	// update offer: on Windows a self-update starts the new process before this
	// one exits, and it needs the port.
	if err := srv.Listen(); err != nil {
		return listenError(err, addr, settings.Port, url)
	}
	writeStartupBanner(os.Stdout, url, telemetry, postureNotice, displaySettingsNotices(settings))
	if newsFeed.Notice != "" {
		fmt.Fprintln(os.Stdout, newsFeed.Notice)
	}
	if !noOpen && !containerPosture {
		go func() { time.Sleep(400 * time.Millisecond); _ = openBrowser(url) }()
	}

	logger.Info("server listening", "addr", addr, "basePath", basePath, "version", version.Get().Version)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start() }()

	select {
	case err := <-errCh:
		logger.Error("server failed to start", "addr", addr, "err", err)
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received")
		fmt.Println("shutting down…")
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutCtx); err != nil {
			logger.Warn("graceful shutdown failed", "err", err)
			return err
		}
		return nil
	}
}

// startupLogo is printed before any other output when the server starts.
const startupLogo = `██████╗ ██╗ █████╗  ██████╗ ██████╗ ██╗██████╗
██╔══██╗██║██╔══██╗██╔════╝ ██╔══██╗██║██╔══██╗
██║  ██║██║███████║██║  ███╗██████╔╝██║██║  ██║
██║  ██║██║██╔══██║██║   ██║██╔══██╗██║██║  ██║
██████╔╝██║██║  ██║╚██████╔╝██║  ██║██║██████╔╝
╚═════╝ ╚═╝╚═╝  ╚═╝ ╚═════╝ ╚═╝  ╚═╝╚═╝╚═════╝
────────────────────────────────────────────────
`

// writeStartupLogo prints the DIAGRID logo; it is the first thing serve outputs.
func writeStartupLogo(w io.Writer) {
	fmt.Fprint(w, startupLogo)
}

// writeStartupBanner prints the lines shown when the server starts: the URL,
// the posture notice (when there is one), the telemetry notice, one line per active display setting, and a hint at
// the REPLAY easter egg.
func writeStartupBanner(w io.Writer, url string, telemetry bool, postureNotice string, displayNotices []string) {
	fmt.Fprintf(w, "Diagrid Dapr Dev Dashboard is starting → %s\n", url)
	if postureNotice != "" {
		fmt.Fprintln(w, postureNotice)
	}
	if telemetry {
		fmt.Fprintln(w, "We're using anonymous usage telemetry to improve the dashboard. Set DEVDASHBOARD_TELEMETRY_OPTOUT=true to disable (restart required).")
	} else {
		fmt.Fprintln(w, "Anonymous usage telemetry is disabled (DEVDASHBOARD_TELEMETRY_OPTOUT=true).")
	}
	for _, n := range displayNotices {
		fmt.Fprintln(w, n)
	}
	fmt.Fprintln(w, "Make sure to try the Konami code and have some fun! ;)")
}

// displaySettingsNotices returns one startup line per active display setting
// (--no-promotion, --resources-collapsed). Nothing is returned for a setting
// that is off.
func displaySettingsNotices(s serveSettings) []string {
	var n []string
	if s.NoPromotion {
		n = append(n, "Promotion banner hidden (--no-promotion / DEVDASHBOARD_NO_PROMOTION).")
	}
	if s.ResourcesCollapsed {
		n = append(n, "Resources sidebar starts collapsed (--resources-collapsed / DEVDASHBOARD_RESOURCES_COLLAPSED).")
	}
	return n
}

// telemetryEnabled reports whether RUM telemetry should run, based on the
// DEVDASHBOARD_TELEMETRY_OPTOUT env var. Read once at process start (via
// getenv) — restart the dashboard for a changed value to take effect.
func telemetryEnabled(getenv func(string) string) bool {
	return !strings.EqualFold(getenv("DEVDASHBOARD_TELEMETRY_OPTOUT"), "true")
}

// listenAddr joins a bind address and port into a listen address, correctly
// bracketing IPv6 literals (e.g. "::" -> "[::]:8080").
func listenAddr(bind string, port int) string {
	return net.JoinHostPort(bind, strconv.Itoa(port))
}

// isLoopbackBind reports whether a bind address is a loopback address the
// dashboard's loopback Host guard is designed for.
func isLoopbackBind(bind string) bool {
	switch bind {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// finalizeSecretReveal forces SecretReveal off whenever the server binds a
// non-loopback address, regardless of container posture. AllowNonLoopback
// (wired to containerPosture, not to --bind) already forces it off inside
// pkg/server for the aspire/container CSRF-guard mode, but host mode can
// still be told to bind 0.0.0.0 while keeping the loopback Host guard; that
// guard only inspects the Host header, so a non-browser client on another
// machine can forge a loopback Host and reach the reveal endpoint. Binding
// non-loopback is the actual exposure, independent of posture, so this check
// is applied unconditionally after posture-specific capabilities are built.
func finalizeSecretReveal(caps server.Capabilities, bind string) server.Capabilities {
	if !isLoopbackBind(bind) {
		caps.SecretReveal = false
	}
	return caps
}

// applyDisplaySettings copies the startup display settings onto the
// capabilities. It is a separate step from capability construction so it
// covers every posture (host, compose and aspire container).
func applyDisplaySettings(caps server.Capabilities, s serveSettings) server.Capabilities {
	caps.HidePromotion = s.NoPromotion
	caps.ResourcesCollapsed = s.ResourcesCollapsed
	return caps
}

func trimSlash(s string) string {
	for len(s) > 0 && s[0] == '/' {
		s = s[1:]
	}
	return s
}

// openBrowser launches the platform browser opener without blocking the
// caller. The child is reaped in a background goroutine (Start without Wait
// would leave a zombie until the dashboard exits); the error return reflects
// only whether the launch succeeded, as before.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// containerCapabilities is the full capability set for container posture
// (aspire or compose with the env contract). Only Workflows and State can be
// on: inside the container there is no host process table for lifecycle, no
// docker socket for the control plane, and no log files to tail, and secret
// reveal is off because the dashboard is served off-host. Every field not set
// here is deliberately false; TestContainerCapabilities pins the whole struct.
func containerCapabilities(mode Mode, storeSet bool, scan discovery.Scanner) *server.Capabilities {
	return &server.Capabilities{
		// Sidecar-gRPC inspection needs no store, so in compose a declared
		// app is enough to enable the workflow routes. Aspire apps are never
		// sidecar-sourced, so aspire keeps the store gate.
		Workflows: workflowsEnabled(mode, storeSet, mode == ModeCompose && anyGRPCAddr(scan)),
		// The State page has no sidecar fallback, so it still needs a store.
		State:            storeSet,
		Mode:             string(mode),
		ContainerPosture: true,
	}
}

// workflowsEnabled decides whether the workflow routes are on in container
// posture: a configured store always enables them; otherwise only compose
// with at least one declared sidecar (sidecar-gRPC inspection needs no
// store). Aspire apps are never sidecar-sourced, so aspire keeps the store
// gate. anyGRPC is only meaningful for compose.
func workflowsEnabled(mode Mode, storeSet, anyGRPC bool) bool {
	return storeSet || (mode == ModeCompose && anyGRPC)
}

// anyGRPCAddr reports whether the contract declared at least one app with a
// resolvable sidecar gRPC endpoint. Because the address is derived from the
// required _DAPR_HTTP value, this is true whenever any app is declared — the
// zero-app case (a store-only dashboard) is the one that returns false.
func anyGRPCAddr(scan discovery.Scanner) bool {
	results, err := scan()
	if err != nil {
		return false
	}
	for _, r := range results {
		if r.DaprGRPCAddr != "" {
			return true
		}
	}
	return false
}
