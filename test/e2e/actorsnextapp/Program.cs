// actorsnextapp is the Dapr.Actors.Next e2e fixture: one "NextCounter" actor
// type. On startup it seeds actors a, b and c with SEED_COUNT through the
// generated proxy, registers the reminder "Tick" and the timer "Beat" on a
// through the daprd HTTP API, then prints ACTORS_NEXT_SEEDED. If seeding fails
// after its retries it prints ACTORS_NEXT_SEED_FAILED and exits non-zero.
//
// Run it under `dapr run --app-protocol grpc --app-port <DaprAppChannel port>`:
// Actors.Next needs a gRPC app channel before daprd accepts its actor stream.
// The Kestrel endpoints in appsettings.json can be overridden with
// Kestrel__Endpoints__Http__Url and Kestrel__Endpoints__DaprAppChannel__Url.

using System.Net.Http.Json;
using ActorsNextApp;
using Dapr.Actors.Next.Abstractions;
using Dapr.Actors.Next.Abstractions.Options;
using Dapr.Actors.Next.Core.Client;

var builder = WebApplication.CreateBuilder(args);
builder.Services.AddDaprActors(o => o.DisableStateMigration = true);

var app = builder.Build();
app.MapGet("/", () => "actorsnextapp");

app.Lifetime.ApplicationStarted.Register(() => _ = Task.Run(() => SeedAsync(app)));

await app.RunAsync();
return;

static async Task SeedAsync(WebApplication app)
{
    var stopping = app.Lifetime.ApplicationStopping;
    try
    {
        var seed = int.Parse(Environment.GetEnvironmentVariable("SEED_COUNT") ?? "7");
        var proxies = app.Services.GetRequiredService<IActorProxyFactory>();

        foreach (var id in new[] { "a", "b", "c" })
        {
            var actor = proxies.Create<ICounterActor>(ActorId.Create(id), "NextCounter");
            // The actor stream to daprd comes up after startup; retry until
            // the actor type is placed.
            await RetryAsync(() => actor.Set("seed", seed, stopping), stopping);
        }

        var daprPort = Environment.GetEnvironmentVariable("DAPR_HTTP_PORT") ?? "3500";
        using var http = new HttpClient { BaseAddress = new Uri($"http://127.0.0.1:{daprPort}") };
        await RetryAsync(async () =>
        {
            var res = await http.PostAsJsonAsync("/v1.0/actors/NextCounter/a/reminders/Tick",
                new { dueTime = "1h" }, stopping);
            res.EnsureSuccessStatusCode();
        }, stopping);
        await RetryAsync(async () =>
        {
            var res = await http.PostAsJsonAsync("/v1.0/actors/NextCounter/a/timers/Beat",
                new { dueTime = "1h", callback = "Beat" }, stopping);
            res.EnsureSuccessStatusCode();
        }, stopping);

        Console.WriteLine("ACTORS_NEXT_SEEDED");
    }
    catch (Exception ex) when (!stopping.IsCancellationRequested)
    {
        Console.Error.WriteLine($"actorsnextapp: seeding failed: {ex}");
        // Tell the test to fail fast instead of waiting out its timeout.
        Console.WriteLine("ACTORS_NEXT_SEED_FAILED");
        Environment.Exit(1);
    }
}

static async Task RetryAsync(Func<Task> op, CancellationToken ct)
{
    for (var attempt = 1; ; attempt++)
    {
        try
        {
            await op();
            return;
        }
        catch (Exception ex) when (attempt < 60 && !ct.IsCancellationRequested)
        {
            Console.Error.WriteLine($"actorsnextapp: attempt {attempt} failed: {ex.Message}");
            await Task.Delay(TimeSpan.FromSeconds(1), ct);
        }
    }
}
