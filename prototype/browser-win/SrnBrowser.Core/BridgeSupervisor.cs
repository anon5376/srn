namespace SrnBrowser.Core;

public sealed class BridgeSupervisor
{
    readonly object gate = new();
    TaskCompletionSource<Bridge> ready = NewSignal();
    static TaskCompletionSource<Bridge> NewSignal() => new(TaskCreationOptions.RunContinuationsAsynchronously);

    public async Task<Bridge> AcquireAsync(CancellationToken ct)
    {
        while (true)
        {
            ct.ThrowIfCancellationRequested();
            TaskCompletionSource<Bridge> observed;
            lock (gate) observed = ready;
            var bridge = await observed.Task.WaitAsync(ct).ConfigureAwait(false);
            lock (gate)
            {
                if (observed != ready) continue;
                if (bridge.IsRunning) return bridge;
                ready = NewSignal();
            }
        }
    }

    public async Task RunAsync(Func<CancellationToken, Task<Bridge>> start, Action<Bridge?, string?> status, CancellationToken ct)
    {
        int delaySeconds = 1;
        try
        {
            while (!ct.IsCancellationRequested)
            {
                Bridge? bridge = null;
                TaskCompletionSource<Bridge>? published = null;
                string failure = "The bridge exited.";
                try
                {
                    bridge = await start(ct);
                    ct.ThrowIfCancellationRequested();
                    lock (gate)
                    {
                        published = ready;
                        published.TrySetResult(bridge);
                    }
                    status(bridge, null);
                    long readyAt = Environment.TickCount64;
                    await bridge.WaitForExitAsync(ct);
                    if (Environment.TickCount64 - readyAt >= 60000) delaySeconds = 1;
                }
                catch (Exception ex) when (!ct.IsCancellationRequested) { failure = ex.Message; }
                finally
                {
                    lock (gate) if (published == ready) ready = NewSignal();
                    try { if (!ct.IsCancellationRequested) status(null, failure); }
                    finally { bridge?.Dispose(); }
                }
                await Task.Delay(TimeSpan.FromSeconds(delaySeconds), ct);
                delaySeconds = Math.Min(delaySeconds * 2, 30);
            }
        }
        catch (Exception) when (ct.IsCancellationRequested) { }
        finally { lock (gate) ready.TrySetCanceled(ct); }
    }
}
