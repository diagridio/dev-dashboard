using Transporter.Seed;

namespace Transporter.Tests;

/// <summary>Records every seed call. FailLocks makes the first N LockPattern calls throw.</summary>
internal sealed class FakePort : ISeedPort
{
    public List<string> Calls { get; } = [];
    public int FailLocks { get; set; }
    public Func<CancellationToken, Task>? LockHook { get; set; }

    public async Task LockPatternAsync(string padId, string lockedOn, int integrity, CancellationToken ct)
    {
        if (LockHook is not null)
        {
            await LockHook(ct);
        }
        lock (Calls)
        {
            if (FailLocks > 0)
            {
                FailLocks--;
                throw new InvalidOperationException("actor stream not ready");
            }
            Calls.Add($"lock {padId} {lockedOn} {integrity}");
        }
    }

    public Task RegisterReminderAsync(string padId, string name, TimeSpan due, TimeSpan period, CancellationToken ct)
    {
        lock (Calls) Calls.Add($"reminder {padId} {name} {due} {period}");
        return Task.CompletedTask;
    }

    public Task RegisterTimerAsync(string padId, string name, string callback, TimeSpan due, TimeSpan period, CancellationToken ct)
    {
        lock (Calls) Calls.Add($"timer {padId} {name} {callback} {due} {period}");
        return Task.CompletedTask;
    }
}
