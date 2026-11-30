namespace Transporter.Seed;

/// <summary>The fixed scenario the transporter app puts on the Dashboard.</summary>
public static class Scenario
{
    public const string ActorType = "TransporterActor";
    public const string CalibrateReminder = "CalibrateEmitters";
    public const string BufferTimer = "BufferCheck";
    public const string BufferTimerPad = "pad-1";

    public static readonly TimeSpan CalibrateInterval = TimeSpan.FromHours(24);
    public static readonly TimeSpan BufferInterval = TimeSpan.FromMinutes(30);

    public static readonly (string Pad, string LockedOn, int Integrity)[] Pads =
    [
        ("pad-1", "away-team", 99),
        ("pad-2", "cargo", 97),
        ("pad-3", "idle", 100),
    ];
}
