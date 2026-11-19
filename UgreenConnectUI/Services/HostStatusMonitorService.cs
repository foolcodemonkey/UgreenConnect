using Microsoft.UI.Dispatching;
using UgreenConnect.Infrastructure;

namespace UgreenConnect.Services;

public sealed class HostStatusMonitorService
{
    private readonly HostApiClient _api;
    private readonly AppState _state;
    private readonly DispatcherQueueTimer _timer;
    private bool _refreshInProgress;

    public HostStatusMonitorService(HostApiClient api, AppState state, DispatcherQueue dispatcherQueue)
    {
        _api = api;
        _state = state;
        _timer = dispatcherQueue.CreateTimer();
        _timer.Interval = TimeSpan.FromSeconds(1);
        _timer.Tick += async (_, _) => await RefreshOnceAsync();
    }

    public void Start()
    {
        _timer.Start();
    }

    public void Stop()
    {
        _timer.Stop();
    }

    public async Task RefreshOnceAsync(CancellationToken ct = default)
    {
        if (_refreshInProgress)
        {
            return;
        }

        try
        {
            _refreshInProgress = true;
            if (!await IsHostApiReachableAsync(ct))
            {
                SetHostWaitingForApi();
                return;
            }

            var runtime = await _api.GetRuntimeStatusAsync(ct);
            var data = await _api.GetHostStatusAsync(ct);
            if (runtime == null && data == null)
            {
                _state.IsHostStarting = true;
                _state.HostApiReady = false;
                _state.HostReady = false;
                _state.MqttReady = false;
                _state.BootstrapPhase = "WAITING_HOST_API";
                _state.ServiceStatusMessage = LocalizedStrings.Get("MainWindow.Service.WaitingHostApi");
                _state.HostState = "STARTING";
                _state.LastError = LocalizedStrings.Get("MainWindow.Service.HostNoStatus");
                return;
            }

            if (data != null)
            {
                _state.HostStatus = data;
                _state.HostState = data.State;
                _state.HostApiReady = data.HostApiReady;
                _state.HostReady = ComputeHostServiceReady(
                    data.HostApiReady,
                    data.State,
                    data.BootstrapError ?? data.LastError);
                _state.MqttReady = data.MqttReady;
                _state.BootstrapPhase = string.IsNullOrWhiteSpace(data.BootstrapPhase) ? "RUNNING" : data.BootstrapPhase;
                _state.IsHostStarting = !_state.HostReady;
                _state.LastError = data.BootstrapError ?? data.LastError ?? string.Empty;
                _state.ServiceStatusMessage = BuildServiceStatusMessage(
                    _state.HostApiReady,
                    _state.HostReady,
                    _state.MqttReady,
                    _state.BootstrapPhase,
                    _state.LastError);
            }

            if (runtime != null)
            {
                _state.HostApiReady = runtime.HostApiReady || _state.HostApiReady;
                _state.HostReady = ComputeHostServiceReady(
                    _state.HostApiReady,
                    string.IsNullOrWhiteSpace(runtime.HostState) ? _state.HostState : runtime.HostState,
                    runtime.BootstrapError ?? runtime.LastError);
                _state.MqttReady = runtime.MqttReady || _state.MqttReady;
                _state.BootstrapPhase = string.IsNullOrWhiteSpace(runtime.BootstrapPhase)
                    ? _state.BootstrapPhase
                    : runtime.BootstrapPhase;
                if (!string.IsNullOrWhiteSpace(runtime.HostState))
                {
                    _state.HostState = runtime.HostState;
                }
                if (!string.IsNullOrWhiteSpace(runtime.LastError))
                {
                    _state.LastError = runtime.LastError;
                }
                _state.IsHostStarting = !_state.HostReady;
                _state.ServiceStatusMessage = BuildServiceStatusMessage(
                    _state.HostApiReady,
                    _state.HostReady,
                    _state.MqttReady,
                    _state.BootstrapPhase,
                    _state.LastError);
            }
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
        }
        catch (Exception)
        {
            _state.IsHostStarting = true;
            _state.HostApiReady = true;
            _state.HostReady = false;
            _state.MqttReady = false;
            _state.HostState = "STARTING";
            _state.BootstrapPhase = "SYNCING_HOST_STATUS";
            _state.LastError = string.Empty;
            _state.ServiceStatusMessage = LocalizedStrings.Get("MainWindow.Service.SyncingState");
        }
        finally
        {
            _refreshInProgress = false;
        }
    }

    private async Task<bool> IsHostApiReachableAsync(CancellationToken ct)
    {
        try
        {
            return await _api.ProbeHealthAsync(ct);
        }
        catch
        {
            return false;
        }
    }

    private void SetHostWaitingForApi()
    {
        var bootstrapPhase = _state.BootstrapPhase;
        if (string.IsNullOrWhiteSpace(bootstrapPhase) ||
            bootstrapPhase is "UI_STARTING" or "HOST_UNREACHABLE" or "SYNCING_HOST_STATUS")
        {
            bootstrapPhase = "WAITING_HOST_API";
        }

        _state.IsHostStarting = true;
        _state.HostApiReady = false;
        _state.HostReady = false;
        _state.MqttReady = false;
        _state.HostState = "STARTING";
        _state.BootstrapPhase = bootstrapPhase;
        _state.LastError = string.Empty;
        _state.ServiceStatusMessage = bootstrapPhase == "HOST_PROCESS_STARTED"
            ? LocalizedStrings.Get("MainWindow.Service.WaitingHostApi")
            : LocalizedStrings.Get("MainWindow.Service.Starting");
    }

    private static string BuildServiceStatusMessage(bool hostApiReady, bool hostReady, bool mqttReady, string bootstrapPhase, string? lastError)
    {
        if (!string.IsNullOrWhiteSpace(lastError) && !hostApiReady)
        {
            return LocalizedStrings.Get("MainWindow.Service.HostStartFailed");
        }
        if (!hostApiReady)
        {
            return LocalizedStrings.Get("MainWindow.Service.Starting");
        }
        if (!hostReady)
        {
            return mqttReady
                ? LocalizedStrings.Format("MainWindow.Service.Initializing", bootstrapPhase)
                : LocalizedStrings.Format("MainWindow.Service.InitializingWaitMqtt", bootstrapPhase);
        }
        return LocalizedStrings.Get("MainWindow.Service.Ready");
    }

    private static bool ComputeHostServiceReady(bool hostApiReady, string? hostState, string? lastError)
    {
        if (!hostApiReady)
        {
            return false;
        }

        if (string.Equals(hostState, "DEGRADED", StringComparison.OrdinalIgnoreCase) &&
            !string.IsNullOrWhiteSpace(lastError))
        {
            return false;
        }

        return true;
    }
}
