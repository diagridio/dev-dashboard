using System.Collections.Immutable;
using Aspire.Hosting.ApplicationModel;
using CommunityToolkit.Aspire.Hosting.Dapr;
using Diagrid.Aspire.Hosting.Dashboard;
using Microsoft.Extensions.DependencyInjection;

// Every host-facing port and path is chosen by the Go e2e test (which uses
// the harness's freePort helper, matching the compose/testcontainers
// fixtures — no hardcoded host ports) and handed in via environment
// variables. The AppHost only pins the resources to those values.
static int RequiredPort(string name)
{
    var raw = Environment.GetEnvironmentVariable(name)
        ?? throw new InvalidOperationException($"{name} not set");
    return int.TryParse(raw, out var port)
        ? port
        : throw new InvalidOperationException($"{name}: expected a port number, got '{raw}'");
}

static string Required(string name) =>
    Environment.GetEnvironmentVariable(name)
    ?? throw new InvalidOperationException($"{name} not set");

// E2E_ASPIRE_VARIANT picks how the dashboard runs (see aspire_e2e_test.go):
//   ""                            AddExecutable in aspire mode with a
//                                 hand-written DEVDASHBOARD_APP_* contract
//                                 for orderservice (the original fixture)
//   integration-container         AddDiagridDashboard (the vendored
//                                 integration), container launch mode
//   integration-executable        AddDiagridDashboard, executable launch mode
//   plain-executable-pinned-port  AddExecutable in aspire mode with no
//                                 contract, so the dashboard scans host
//                                 processes; actorservice has a pinned port
// Every variant but "" also runs actorservice.
var variant = Environment.GetEnvironmentVariable("E2E_ASPIRE_VARIANT") ?? "";
string[] variants = ["", "integration-container", "integration-executable", "plain-executable-pinned-port"];
if (!variants.Contains(variant))
{
    throw new InvalidOperationException($"E2E_ASPIRE_VARIANT: unknown variant '{variant}'");
}

var orderServiceDaprHttpPort = RequiredPort("ORDERSERVICE_DAPR_HTTP_PORT");
// Directory the Go test wrote e2easpirestatestore.yaml into (redisHost
// already points at the chosen redis port). Shared by the daprd sidecar
// (loads the component) and the dashboard (DEVDASHBOARD_RESOURCES_PATH).
var componentsDir = Required("COMPONENTS_DIR");

var builder = DistributedApplication.CreateBuilder(new DistributedApplicationOptions
{
    Args = args,
    // The e2e fixture has no trusted dev certificate and does not need TLS
    // between resources; forcing plain HTTP avoids cert-trust prompts/failures
    // and the redis container's default TLS listener.
    DeveloperCertificateDefaultHttpsTerminationEnabled = false,
    AllowUnsecuredTransport = true,
    // No need for the Aspire dashboard UI in this headless e2e fixture.
    DisableDashboard = true,
});

// NOTE: Redis (the actor state store) is intentionally NOT an Aspire resource.
// The daprd sidecar loads the state-store component during startup and FATALLY
// EXITS if Redis isn't yet accepting connections. Aspire starts the sidecar as
// its own resource outside the WaitFor graph (WaitFor on the sidecar is not
// honored), so it always races an Aspire-managed Redis container and loses
// under load. Instead the Go test starts Redis and waits for it to accept
// connections BEFORE launching this AppHost, and the component YAML it writes
// points daprd at 127.0.0.1:<redisPort>. That makes the sidecar's component
// init race-free by construction.

// The OrderService Dapr workflow app, with its sidecar HTTP port pinned to
// the test-chosen port so the dashboard's env contract (below) can name it.
var orders = builder.AddProject<Projects.OrderService>("orderservice")
    .WithDaprSidecar(new DaprSidecarOptions
    {
        AppId = "orderservice",
        DaprHttpPort = orderServiceDaprHttpPort,
        ResourcesPaths = ImmutableHashSet.Create(componentsDir),
        // Reuse the placement/scheduler containers `dapr init` already runs
        // on this machine instead of having Aspire try to provision its own.
        PlacementHostAddress = "localhost:50005",
        SchedulerHostAddress = "localhost:50006",
    });

// The actor app the actor pages are checked against. Its HTTP endpoint is
// proxied by Aspire, except in the pinned-port variant: there the app listens
// on the test-chosen port itself (no DCP proxy listener), which is the case
// the dashboard's host scan used to drop.
if (variant != "")
{
    var actorService = builder.AddProject<Projects.ActorService>("actorservice", launchProfileName: null)
        .WithEnvironment("SEED_COUNT", Required("ACTORSERVICE_SEED_COUNT"));
    int? actorServiceAppPort = null;
    if (variant == "plain-executable-pinned-port")
    {
        actorServiceAppPort = RequiredPort("ACTORSERVICE_APP_PORT");
        actorService.WithHttpEndpoint(port: actorServiceAppPort, isProxied: false);
    }
    else
    {
        actorService.WithHttpEndpoint();
    }
    actorService.WithDaprSidecar(new DaprSidecarOptions
    {
        AppId = "actorservice",
        AppPort = actorServiceAppPort,
        ResourcesPaths = ImmutableHashSet.Create(componentsDir),
        PlacementHostAddress = "localhost:50005",
        SchedulerHostAddress = "localhost:50006",
    });
}

var dashPort = RequiredPort("DASH_PORT");

switch (variant)
{
    case "integration-container":
    {
        // The dashboard image built from this branch (the published image
        // predates the contract it is tested against).
        var dashboard = builder.AddDiagridDashboard("dashboard",
            new DiagridDashboardConfiguration
            {
                // The component the sidecars load (redisHost 127.0.0.1): the
                // dashboard container reaches loopback store hosts through
                // host.docker.internal by itself.
                ComponentsPath = componentsDir,
                ComponentFile = "e2easpirestatestore.yaml",
                Port = dashPort,
            },
            new ContainerLaunchMode { Image = Required("DASH_IMAGE"), Version = Required("DASH_IMAGE_TAG") });
        // host.docker.internal is Docker Desktop's name for the host; on Linux
        // the container needs it mapped to reach the test's Redis.
        ((IResourceBuilder<ContainerResource>)dashboard)
            .WithContainerRuntimeArgs("--add-host", "host.docker.internal:host-gateway");
        break;
    }
    case "integration-executable":
        builder.AddDiagridDashboard("dashboard",
            new DiagridDashboardConfiguration
            {
                ComponentsPath = componentsDir,
                ComponentFile = "e2easpirestatestore.yaml",
                Port = dashPort,
            },
            new ExecutableLaunchMode(Required("DASH_BIN")));
        break;
    case "plain-executable-pinned-port":
        // No DEVDASHBOARD_* variables at all: the dashboard finds the apps,
        // their sidecars and the store by scanning host processes.
        builder.AddExecutable("dashboard", Required("DASH_BIN"), componentsDir,
            "--mode", "aspire", "--port", dashPort.ToString(), "--no-open");
        break;
    default:
    {
        // Pre-formatted into plain string locals: passing an interpolated string
        // literal directly to WithEnvironment binds to its ExpressionInterpolatedStringHandler
        // overload (for capturing resource references), which rejects a plain int
        // hole like {orderServiceDaprHttpPort}.
        string orderServiceDaprHttpUrl = "http://localhost:" + orderServiceDaprHttpPort;
        string stateStoreFile = Path.Combine(componentsDir, "e2easpirestatestore.yaml");

        // The dashboard is launched by the AppHost as a plain executable resource in
        // aspire mode. `.WithReference(orders)` alone does not inject the
        // DEVDASHBOARD_APP_* env contract the dashboard's aspire scanner reads
        // (pkg/discovery/scan_aspire.go) — it must be set explicitly.
        builder.AddExecutable("dashboard", Required("DASH_BIN"), componentsDir,
                "--mode", "aspire", "--port", dashPort.ToString(), "--bind", "0.0.0.0", "--no-open")
            .WithEnvironment("DEVDASHBOARD_APP_COUNT", "1")
            .WithEnvironment("DEVDASHBOARD_APP_0_ID", "orderservice")
            .WithEnvironment("DEVDASHBOARD_APP_0_DAPR_HTTP", orderServiceDaprHttpUrl)
            .WithEnvironment("DEVDASHBOARD_RESOURCES_PATH", componentsDir)
            // Workflows capability in aspire container posture is gated on an
            // explicit state-store component path (cmd/root.go: caps.Workflows =
            // settings.StateStore != ""); auto-detect across ResourcesPaths is not
            // enough here.
            .WithEnvironment("DEVDASHBOARD_STATESTORE_FILE", stateStoreFile);
        break;
    }
}

var app = builder.Build();

// Aspire runs headless here (DisableDashboard) and does not otherwise surface
// child-resource logs. Forward every resource's logs to the AppHost's stdout so
// CI captures daprd/OrderService output — the only window into why the sidecar
// fails to initialize on the runner.
_ = Task.Run(async () =>
{
    var notifications = app.Services.GetRequiredService<ResourceNotificationService>();
    var loggers = app.Services.GetRequiredService<ResourceLoggerService>();
    var watched = new HashSet<string>();
    await foreach (var evt in notifications.WatchAsync())
    {
        if (!watched.Add(evt.ResourceId))
        {
            continue;
        }
        var resourceId = evt.ResourceId;
        _ = Task.Run(async () =>
        {
            await foreach (var batch in loggers.WatchAsync(resourceId))
            {
                foreach (var line in batch)
                {
                    Console.WriteLine($"[resource:{resourceId}] {line.Content}");
                }
            }
        });
    }
});

app.Run();
