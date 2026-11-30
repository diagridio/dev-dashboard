// transporter: the demo's Dapr.Actors.Next app. It hosts TransporterActor pad-1 to pad-3 next to
// bridge's classic actors. Actors.Next needs a gRPC app channel, so the sidecar runs with
// `appProtocol: grpc` against the HTTP/2 Kestrel endpoint (6005); /demo/status and /demo/reset
// stay on HTTP/1 (6004), which demo/scripts/reset.sh calls directly. Ports are in appsettings.json.

using Dapr.Actors.Next.Abstractions.Options;
using Dapr.Actors.Next.Core.Client;
using Transporter.Seed;

var builder = WebApplication.CreateBuilder(args);

builder.Services.AddDaprActors();
builder.Services.AddSingleton<ISeedPort>(sp =>
{
    var daprPort = Environment.GetEnvironmentVariable("DAPR_HTTP_PORT") ?? "3504";
    var http = new HttpClient { BaseAddress = new Uri($"http://127.0.0.1:{daprPort}") };
    return new DaprSeedPort(sp.GetRequiredService<IActorProxyFactory>(), http);
});
builder.Services.AddSingleton(sp => new DemoController(
    sp.GetRequiredService<ISeedPort>(),
    sp.GetRequiredService<ILoggerFactory>().CreateLogger("transporter.seed")));
builder.Services.AddHostedService<SeedHostedService>();

var app = builder.Build();

app.MapGet("/demo/status", (DemoController demo) =>
{
    var (seeded, error) = demo.Status();
    return error is null
        ? Results.Json(new { seeded })
        : Results.Json(new { seeded, error });
});

app.MapPost("/demo/reset", (DemoController demo) =>
{
    demo.StartReset();
    return Results.Accepted();
});

app.Run();

public sealed class SeedHostedService(DemoController demo, ILoggerFactory logs) : BackgroundService
{
    private readonly ILogger _log = logs.CreateLogger("transporter.seed");

    protected override async Task ExecuteAsync(CancellationToken stoppingToken)
    {
        try
        {
            await demo.SeedWithRetryAsync(TimeSpan.FromMinutes(5), stoppingToken);
            _log.LogInformation("Transporter demo seeded");
        }
        catch (OperationCanceledException)
        {
            _log.LogError("Transporter seed did not complete before its deadline");
        }
    }
}
