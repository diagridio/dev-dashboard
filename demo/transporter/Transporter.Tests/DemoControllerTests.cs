using Transporter.Seed;
using Microsoft.Extensions.Logging.Abstractions;

namespace Transporter.Tests;

public class DemoControllerTests
{
    private static readonly TimeSpan Fast = TimeSpan.FromMilliseconds(5);

    private static DemoController Make(FakePort port) =>
        new(port, NullLogger.Instance) { RetryDelay = Fast, ResetDeadline = TimeSpan.FromSeconds(5) };

    [Fact]
    public async Task SeedWithRetry_RetriesUntilPortSucceeds()
    {
        var port = new FakePort { FailLocks = 2 };
        var demo = Make(port);
        await demo.SeedWithRetryAsync(TimeSpan.FromSeconds(5), CancellationToken.None);
        Assert.Equal((true, null), demo.Status());
        Assert.Equal(3, port.Calls.Count(c => c.StartsWith("lock ")));
    }

    [Fact]
    public async Task Status_ReportsLastErrorWhileUnseeded()
    {
        var demo = Make(new FakePort { FailLocks = 1 });
        Assert.Equal((false, null), demo.Status());
        await Assert.ThrowsAsync<InvalidOperationException>(() => demo.SeedOnceAsync(CancellationToken.None));
        var (seeded, error) = demo.Status();
        Assert.False(seeded);
        Assert.Equal("actor stream not ready", error);
    }

    [Fact]
    public async Task Reset_ClearsSeededUntilReseedCompletes()
    {
        var port = new FakePort();
        var demo = Make(port);
        await demo.SeedOnceAsync(CancellationToken.None);
        Assert.True(demo.Status().Seeded);

        var gate = new TaskCompletionSource();
        port.LockHook = _ => gate.Task;
        var running = demo.StartReset();
        Assert.NotNull(running);
        Assert.False(demo.Status().Seeded);
        Assert.Null(demo.StartReset()); // a reset in flight makes a second one a no-op

        gate.SetResult();
        await running!;
        Assert.True(demo.Status().Seeded);
        Assert.Equal(6, port.Calls.Count(c => c.StartsWith("lock ")));
        Assert.NotNull(demo.StartReset()); // allowed again once the first finished
    }

    [Fact]
    public async Task SeedRacingReset_DoesNotMarkSeeded()
    {
        var gate = new TaskCompletionSource();
        var port = new FakePort { LockHook = _ => gate.Task };
        var demo = Make(port);
        var seeding = demo.SeedOnceAsync(CancellationToken.None);
        var reset = demo.StartReset();
        Assert.NotNull(reset);
        gate.SetResult();
        await seeding;
        Assert.False(demo.Status().Seeded); // the startup seed must not claim seeded while the reset runs
        await reset!;
        Assert.True(demo.Status().Seeded);
    }
}
