using Dapr.Actors.Next.Abstractions;
using Dapr.Actors.Next.Abstractions.Attributes;
using Dapr.Actors.Next.Abstractions.State;
using Dapr.Actors.Next.Core.Activation;

namespace Transporter.Actors;

/// <summary>What a transporter pad has locked on to. Stored as the "pattern-buffer" state.</summary>
public sealed class PatternBuffer
{
    public string LockedOn { get; set; } = "idle";

    public int Integrity { get; set; } = 100;
}

public sealed record EnergizeResult(string Pad, string Target, int Crew, int Integrity);

[GenerateActorClient]
public interface ITransporterActor : IActor
{
    /// <summary>Beams <paramref name="crew"/> people to <paramref name="target"/>. Two arguments,
    /// so it's called from outside with a JSON object keyed by parameter name.</summary>
    Task<EnergizeResult> Energize(string target, int crew, CancellationToken cancellationToken = default);

    /// <summary>Sets the pattern buffer. The demo seeder uses it.</summary>
    Task LockPattern(string lockedOn, int integrity, CancellationToken cancellationToken = default);

    /// <summary>Callback for the CalibrateEmitters reminder: in Actors.Next a reminder's name is
    /// the method it calls.</summary>
    Task CalibrateEmitters(CancellationToken cancellationToken = default);

    /// <summary>Callback for the BufferCheck timer.</summary>
    Task BufferCheck(CancellationToken cancellationToken = default);
}

[DaprActor("TransporterActor")]
public sealed class TransporterActor(ActorActivationContext context) : Actor, ITransporterActor
{
    public const string BufferState = "pattern-buffer";

    protected override ActorId Id => context.ActorId;

    protected override IActorStateAccessor State => context.State;

    public async Task<EnergizeResult> Energize(string target, int crew, CancellationToken cancellationToken = default)
    {
        var buffer = await State.GetOrCreateAsync(BufferState, () => new PatternBuffer(), cancellationToken);
        buffer.Value.LockedOn = target;
        return new EnergizeResult(Id.ToString(), target, crew, buffer.Value.Integrity);
    }

    public async Task LockPattern(string lockedOn, int integrity, CancellationToken cancellationToken = default)
    {
        var buffer = await State.GetOrCreateAsync(BufferState, () => new PatternBuffer(), cancellationToken);
        buffer.Value.LockedOn = lockedOn;
        buffer.Value.Integrity = integrity;
    }

    // Both callbacks are scheduled far apart (24 h and 30 min), so the demo's state stays fixed.
    public Task CalibrateEmitters(CancellationToken cancellationToken = default) => Task.CompletedTask;

    public Task BufferCheck(CancellationToken cancellationToken = default) => Task.CompletedTask;
}
