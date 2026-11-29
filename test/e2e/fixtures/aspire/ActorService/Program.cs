// ActorService is the .NET twin of test/e2e/actorapp, used only by the Aspire
// e2e test. It hosts one actor type, Counter, and on start seeds actors a, b
// and c (one saved "count" state key each, set to SEED_COUNT, default 1), a
// reminder "tick" on a and a timer "beat" on a. Its /dapr/config reports
// actorIdleTimeout 15m so the dashboard has a non-default value to show.
using System.Reflection;
using Dapr.Actors;
using Dapr.Actors.Client;
using Dapr.Actors.Runtime;

var seedCount = int.TryParse(Environment.GetEnvironmentVariable("SEED_COUNT"), out var n) ? n : 1;

var builder = WebApplication.CreateBuilder(args);
builder.Services.AddActors(options =>
{
    options.Actors.RegisterActor<Counter>();
    options.ActorIdleTimeout = TimeSpan.FromMinutes(15);
});

var app = builder.Build();
app.MapActorsHandlers();

app.Lifetime.ApplicationStarted.Register(() => _ = Task.Run(() => SeedAsync(seedCount)));
app.Run();

// SeedAsync sets every ID's count (non-remoting calls, so the state is plain
// JSON like actorapp's), then has a register the reminder and the timer.
static async Task SeedAsync(int count)
{
    try
    {
        foreach (var id in new[] { "a", "b", "c" })
        {
            await CallAsync(id, proxy => proxy.InvokeMethodAsync<int, int>("Set", count));
        }
        await CallAsync("a", proxy => proxy.InvokeMethodAsync("Schedule"));
        var sdk = typeof(ActorProxy).Assembly
            .GetCustomAttribute<AssemblyInformationalVersionAttribute>()?.InformationalVersion ?? "unknown";
        Console.WriteLine($"ACTORS_SEEDED dotnet-sdk {sdk}");
    }
    catch (Exception ex)
    {
        Console.WriteLine($"ACTORS_SEED_FAILED {ex}");
    }
}

// CallAsync retries a call for up to a minute: the sidecar needs a moment to
// reach the app and placement.
static async Task CallAsync(string id, Func<ActorProxy, Task> call)
{
    var proxy = ActorProxy.Create(new ActorId(id), nameof(Counter));
    for (var i = 0; ; i++)
    {
        try
        {
            await call(proxy);
            return;
        }
        catch when (i < 60)
        {
            await Task.Delay(TimeSpan.FromSeconds(1));
        }
    }
}

public interface ICounter : IActor
{
    Task<int> Set(int n);
    Task<int> Get();
    Task<int> Increment();
    Task Schedule();
    Task Beat();
}

// Counter keeps one integer in actor state under the key "count".
public sealed class Counter(ActorHost host) : Actor(host), ICounter, IRemindable
{
    public async Task<int> Set(int n)
    {
        await StateManager.SetStateAsync("count", n);
        return n;
    }

    public async Task<int> Get()
    {
        var count = await StateManager.TryGetStateAsync<int>("count");
        return count.HasValue ? count.Value : 0;
    }

    public async Task<int> Increment()
    {
        var n = await Get() + 1;
        await StateManager.SetStateAsync("count", n);
        return n;
    }

    // Schedule registers the reminder "tick" and the timer "beat".
    public async Task Schedule()
    {
        await RegisterReminderAsync("tick", null, TimeSpan.FromHours(1), TimeSpan.FromHours(1));
        await RegisterTimerAsync("beat", nameof(Beat), null, TimeSpan.FromHours(1), TimeSpan.FromHours(1));
    }

    // Beat is the timer callback.
    public Task Beat() => Task.CompletedTask;

    public Task ReceiveReminderAsync(string reminderName, byte[] state, TimeSpan dueTime, TimeSpan period) =>
        Task.CompletedTask;
}
