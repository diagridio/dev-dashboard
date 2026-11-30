using Dapr.Actors.Next.Abstractions;
using Dapr.Actors.Next.Abstractions.Attributes;
using Dapr.Actors.Next.Abstractions.State;
using Dapr.Actors.Next.Core.Activation;

namespace ActorsNextApp;

[GenerateActorClient]
public interface ICounterActor : IActor
{
    Task<int> Get(CancellationToken cancellationToken = default);

    Task Set(string label, int value, CancellationToken cancellationToken = default);

    // Tick is the reminder callback and Beat the timer callback. Both are
    // registered due in an hour, so they never fire during a test.
    Task Tick(CancellationToken cancellationToken = default);

    Task Beat(CancellationToken cancellationToken = default);
}

[DaprActor("NextCounter")]
public sealed class CounterActor(ActorActivationContext context) : Actor, ICounterActor
{
    protected override ActorId Id => context.ActorId;

    protected override IActorStateAccessor State => context.State;

    public async Task<int> Get(CancellationToken cancellationToken = default)
    {
        var count = await State.GetOrCreateAsync("count", () => 0, cancellationToken);
        return count.Value;
    }

    public async Task Set(string label, int value, CancellationToken cancellationToken = default)
    {
        var count = await State.GetOrCreateAsync("count", () => 0, cancellationToken);
        count.Value = value;
    }

    public Task Tick(CancellationToken cancellationToken = default) => Task.CompletedTask;

    public Task Beat(CancellationToken cancellationToken = default) => Task.CompletedTask;
}
