namespace Transporter.Seed;

/// <summary>The Dapr calls the seeder makes, behind an interface so tests can fake them.</summary>
public interface ISeedPort
{
    Task LockPatternAsync(string padId, string lockedOn, int integrity, CancellationToken ct);

    Task RegisterReminderAsync(string padId, string name, TimeSpan due, TimeSpan period, CancellationToken ct);

    Task RegisterTimerAsync(string padId, string name, string callback, TimeSpan due, TimeSpan period, CancellationToken ct);
}
