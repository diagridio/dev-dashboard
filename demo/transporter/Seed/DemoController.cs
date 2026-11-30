using Microsoft.Extensions.Logging;

namespace Transporter.Seed;

/// <summary>Seeds the scenario on startup and on POST /demo/reset, and answers /demo/status.
/// Same contract as the bridge app's controller, so demo/scripts/reset.sh can poll it.</summary>
public sealed class DemoController(ISeedPort port, ILogger log)
{
    private readonly SemaphoreSlim _mu = new(1, 1);
    private readonly object _flag = new();
    private volatile bool _seeded;
    private volatile string? _lastError;
    private int _resetting;

    public TimeSpan ResetDeadline { get; init; } = TimeSpan.FromMinutes(2);
    public TimeSpan RetryDelay { get; init; } = TimeSpan.FromSeconds(1);

    public (bool Seeded, string? Error) Status() => (_seeded, _seeded ? null : _lastError);

    public async Task SeedOnceAsync(CancellationToken ct)
    {
        await _mu.WaitAsync(ct);
        try
        {
            try
            {
                await Seeder.RunAsync(port, ct);
                _lastError = null;
            }
            catch (Exception e) when (e is not OperationCanceledException)
            {
                _lastError = e.Message;
                throw;
            }
            lock (_flag)
            {
                // A reset accepted while this seed ran owns the seeded flag now.
                if (Volatile.Read(ref _resetting) == 0)
                {
                    _seeded = true;
                }
            }
        }
        finally
        {
            _mu.Release();
        }
    }

    /// <summary>Retries until the seed succeeds: the app starts before daprd has accepted its
    /// actor stream, so the first proxy calls fail.</summary>
    public async Task SeedWithRetryAsync(TimeSpan total, CancellationToken ct)
    {
        using var cts = CancellationTokenSource.CreateLinkedTokenSource(ct);
        cts.CancelAfter(total);
        while (true)
        {
            try
            {
                await SeedOnceAsync(cts.Token);
                return;
            }
            catch (Exception e) when (e is not OperationCanceledException)
            {
                log.LogWarning("Seed attempt failed: {Error}", e.Message);
            }
            await Task.Delay(RetryDelay, cts.Token);
        }
    }

    /// <summary>Starts an async reseed. Returns the running task, or null when a reset is already
    /// in flight (the caller still answers 202).</summary>
    public Task? StartReset()
    {
        lock (_flag)
        {
            if (Interlocked.CompareExchange(ref _resetting, 1, 0) != 0)
            {
                return null;
            }
            _seeded = false;
        }
        return Task.Run(ResetWithRetryAsync);
    }

    private async Task ResetWithRetryAsync()
    {
        try
        {
            using var cts = new CancellationTokenSource(ResetDeadline);
            var ct = cts.Token;
            while (true)
            {
                await _mu.WaitAsync(ct);
                try
                {
                    _seeded = false;
                    await Seeder.RunAsync(port, ct);
                    _lastError = null;
                    _seeded = true;
                    return;
                }
                catch (Exception e) when (e is not OperationCanceledException)
                {
                    _lastError = e.Message;
                    log.LogWarning("Demo reset attempt failed: {Error}", e.Message);
                }
                finally
                {
                    _mu.Release();
                }
                await Task.Delay(RetryDelay, ct);
            }
        }
        catch (OperationCanceledException)
        {
            _lastError ??= "reset timed out";
            log.LogError("Demo reset gave up: {Error}", _lastError);
        }
        finally
        {
            Volatile.Write(ref _resetting, 0);
        }
    }
}
