namespace Transporter.Seed;

public static class Seeder
{
    /// <summary>Writes the fixed scenario. Every call overwrites state, reminders and timers by
    /// name, so running it again (a reset, or a restart without a Redis flush) is safe.</summary>
    public static async Task RunAsync(ISeedPort port, CancellationToken ct)
    {
        foreach (var (pad, lockedOn, integrity) in Scenario.Pads)
        {
            await port.LockPatternAsync(pad, lockedOn, integrity, ct);
            await port.RegisterReminderAsync(pad, Scenario.CalibrateReminder,
                Scenario.CalibrateInterval, Scenario.CalibrateInterval, ct);
        }
        await port.RegisterTimerAsync(Scenario.BufferTimerPad, Scenario.BufferTimer, Scenario.BufferTimer,
            Scenario.BufferInterval, Scenario.BufferInterval, ct);
    }
}
