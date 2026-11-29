using System.IO;
using Aspire.Hosting;
using Aspire.Hosting.ApplicationModel;
using CopperDusk.Aspire.Hosting.Yaml;

namespace Diagrid.Aspire.Hosting.Dashboard;

/// <summary>
///     Runs the Diagrid Dashboard as a local executable (a process on the host) instead of a container.
///     <br /><br />
///     Useful when you already have the dashboard binary available locally &mdash; for example when developing the
///     dashboard itself &mdash; and don't want a container runtime in the loop.
/// </summary>
/// <param name="Command">
///     Path to (or name resolvable on <c>PATH</c> of) the dashboard executable to run.
/// </param>
public sealed record ExecutableLaunchMode(string Command) : DiagridDashboardLaunchMode
{
    /// <summary>
    ///     Port the dashboard binary listens on when not told otherwise. Mirrors the container's fixed port so the
    ///     same binary behaves the same either way.
    /// </summary>
    private const int DefaultHttpPort = 8080;

    /// <summary>
    ///     Working directory the process is started in. Defaults to the AppHost's current directory.
    /// </summary>
    public string WorkingDirectory { get; init; } = ".";

    /// <summary>
    ///     Name of the environment variable the resolved HTTP port is injected into. Defaults to
    ///     <c>DEVDASHBOARD_PORT</c>, which the dashboard binary reads. Set <c>null</c> to not inject anything and let
    ///     the binary bind its own default.
    /// </summary>
    public string? PortEnvironmentVariable { get; init; } = "DEVDASHBOARD_PORT";

    /// <inheritdoc />
    public string ResolveComponentsPath(IResourceBuilder<YamlFileGroupResource> components) =>
        // note: a local process reaches its dependencies from the host, so it wants the host-perspective copy.
        components.Resource.HostPath;

    /// <inheritdoc />
    public IResourceBuilder<IDiagridDashboardResource> Launch(
        IDistributedApplicationBuilder builder,
        string name,
        DiagridDashboardConfiguration configuration
    )
    {
        var workingDirectory = string.IsNullOrEmpty(WorkingDirectory) ? "." : WorkingDirectory;

        var dashboard = builder
            .AddResource(new DiagridDashboardExecutableResource(name, Command, workingDirectory))
            // note: no bind mount off the host, so the state store file points straight at the components on disk.
            .WithEnvironment("DEVDASHBOARD_STATESTORE_FILE", Path.Combine(configuration.ComponentsPath, configuration.ComponentFile))
            .WithEnvironment("DEVDASHBOARD_MODE", "aspire")
            // note: the binary would otherwise open a browser tab; Aspire's own dashboard already links to it.
            .WithArgs("--no-open")
        ;

        // note: when the port is handed over through the environment, let Aspire pick a free target port so the dashboard
        // doesn't clash with another process on 8080. Without that variable the binary can only bind its own default.
        dashboard.WithHttpEndpoint(
            port: configuration.Port,
            targetPort: PortEnvironmentVariable is null ? DefaultHttpPort : null,
            env: PortEnvironmentVariable);

        return dashboard;
    }
}
