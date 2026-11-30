using System.Net.Http.Json;
using Dapr.Actors.Next.Abstractions;
using Dapr.Actors.Next.Core.Client;
using Transporter.Actors;

namespace Transporter.Seed;

/// <summary>Seeds through the Actors.Next proxy (state) and the daprd HTTP API (reminders and
/// timers, which daprd stores and overwrites by name).</summary>
public sealed class DaprSeedPort(IActorProxyFactory proxies, HttpClient dapr) : ISeedPort
{
    public Task LockPatternAsync(string padId, string lockedOn, int integrity, CancellationToken ct) =>
        proxies.Create<ITransporterActor>(ActorId.Create(padId), Scenario.ActorType)
            .LockPattern(lockedOn, integrity, ct);

    public async Task RegisterReminderAsync(string padId, string name, TimeSpan due, TimeSpan period, CancellationToken ct)
    {
        var res = await dapr.PostAsJsonAsync($"/v1.0/actors/{Scenario.ActorType}/{padId}/reminders/{name}",
            new { dueTime = Duration(due), period = Duration(period) }, ct);
        res.EnsureSuccessStatusCode();
    }

    public async Task RegisterTimerAsync(string padId, string name, string callback, TimeSpan due, TimeSpan period, CancellationToken ct)
    {
        var res = await dapr.PostAsJsonAsync($"/v1.0/actors/{Scenario.ActorType}/{padId}/timers/{name}",
            new { dueTime = Duration(due), period = Duration(period), callback }, ct);
        res.EnsureSuccessStatusCode();
    }

    // daprd accepts Go durations such as "24h0m0s".
    private static string Duration(TimeSpan t) => $"{(int)t.TotalHours}h{t.Minutes}m{t.Seconds}s";
}
