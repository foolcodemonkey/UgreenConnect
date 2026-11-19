using Microsoft.UI.Dispatching;
using UgreenConnect.Infrastructure;

namespace UgreenConnect.Services;

public sealed class SessionHeartbeatService
{
    private readonly AuthService _auth;
    private readonly AppState _state;
    private readonly DispatcherQueueTimer _timer;
    private bool _checkInProgress;

    public SessionHeartbeatService(AuthService auth, AppState state, DispatcherQueue dispatcherQueue)
    {
        _auth = auth;
        _state = state;
        _timer = dispatcherQueue.CreateTimer();
        _timer.Interval = TimeSpan.FromSeconds(10);
        _timer.Tick += async (_, _) => await CheckOnceAsync();
    }

    public void Start()
    {
        _timer.Start();
    }

    public void Stop()
    {
        _timer.Stop();
    }

    public async Task CheckOnceAsync(CancellationToken ct = default)
    {
        if (_checkInProgress || !_state.IsLoggedIn)
        {
            return;
        }

        try
        {
            _checkInProgress = true;
            var result = await _auth.CheckHeartbeatAsync(ct);
            if (result.ShouldInvalidateSession)
            {
                UiLogger.Warn(
                    $"heartbeat session invalid, state switched to login: http={result.HttpStatusCode} biz={(result.BusinessCode.HasValue ? result.BusinessCode.Value.ToString() : "-")} message={result.Message}");
            }
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
        }
        finally
        {
            _checkInProgress = false;
        }
    }
}
