using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using UgreenConnect.Infrastructure;
using UgreenConnect.Models;
using System.Collections.ObjectModel;
using System.ComponentModel;
using System.Collections.Generic;
using System.Linq;
using System.Runtime.CompilerServices;
using System.Threading;

namespace UgreenConnect.Pages;

public sealed partial class ConnectionPage : Page
{
    private readonly ConnectionViewModel _viewModel = new();
    private DateTimeOffset? _runningSince;
    private bool _wasConnected;
    private bool _isRunning;
    private CancellationTokenSource? _statusRefreshCts;
    private DispatcherQueueTimer? _durationTimer;
    private bool _statusRefreshInFlight;
    private bool _deviceActionInFlight;
    private ACCDevicesData? _accDevices;

    public ConnectionPage()
    {
        InitializeComponent();
        DataContext = _viewModel;
        ApplyVisualState(ConnectionVisualState.Normal, true);
        Loaded += ConnectionPage_Loaded;
        Unloaded += ConnectionPage_Unloaded;
        SizeChanged += ConnectionPage_SizeChanged;
    }

    private async void ConnectionPage_Loaded(object sender, RoutedEventArgs e)
    {
        if (XamlRoot != null)
        {
            XamlRoot.Changed -= XamlRoot_Changed;
            XamlRoot.Changed += XamlRoot_Changed;
        }

        ApplyResponsiveLayout();

        _durationTimer = DispatcherQueue.CreateTimer();
        _durationTimer.Interval = TimeSpan.FromSeconds(1);
        _durationTimer.Tick += (_, _) => UpdateDurationText();
        _durationTimer.Start();

        await LoadACCDevicesAsync(force: true);
        await RefreshConnectStatusAsync();
        StartConnectStatusWatch();
    }

    private void ConnectionPage_Unloaded(object sender, RoutedEventArgs e)
    {
        if (XamlRoot != null)
        {
            XamlRoot.Changed -= XamlRoot_Changed;
        }

        _statusRefreshCts?.Cancel();
        _statusRefreshCts?.Dispose();
        _statusRefreshCts = null;
        _durationTimer?.Stop();
        _durationTimer = null;
    }

    private void ConnectionPage_SizeChanged(object sender, SizeChangedEventArgs e)
    {
        ApplyResponsiveLayout();
    }

    private void XamlRoot_Changed(XamlRoot sender, XamlRootChangedEventArgs args)
    {
        ApplyResponsiveLayout();
    }

    private void StartConnectStatusWatch()
    {
        _statusRefreshCts?.Cancel();
        _statusRefreshCts?.Dispose();
        _statusRefreshCts = new CancellationTokenSource();
        _ = WatchConnectStatusAsync(_statusRefreshCts.Token);
    }

    private async Task WatchConnectStatusAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            await RefreshConnectStatusAsync(waitForChange: true, ct);
            await RefreshConnectStatusAsync(waitForChange: false, ct);
            try
            {
                await Task.Delay(TimeSpan.FromMilliseconds(250), ct);
            }
            catch (OperationCanceledException)
            {
                return;
            }
        }
    }

    private async Task RefreshConnectStatusAsync(bool waitForChange = false, CancellationToken ct = default)
    {
        if (_statusRefreshInFlight)
        {
            return;
        }

        _statusRefreshInFlight = true;
        try
        {
            var connect = await App.CurrentApp.HostApi.GetConnectStatusAsync(waitForChange, ct);
            if (connect != null)
            {
                if (!string.IsNullOrWhiteSpace(connect.ErrorMessage))
                {
                    App.CurrentApp.State.LastError = connect.ErrorMessage!;
                }

                var visualState = ConnectionStatePolicy.ResolveHostState(connect.State, connect.Connecting);

                if (visualState == ConnectionVisualState.Connecting)
                {
                    _isRunning = false;
                    _runningSince = null;
                    _wasConnected = false;
                    App.CurrentApp.State.ConnectionRunningSince = null;
                    _viewModel.DurationText = "00:00:00";
                    ApplyVisualState(ConnectionVisualState.Connecting, false);
                }
                else if (visualState == ConnectionVisualState.Disconnecting)
                {
                    _isRunning = false;
                    ApplyVisualState(ConnectionVisualState.Disconnecting, false);
                }
                else if (visualState == ConnectionVisualState.Connected)
                {
                    _isRunning = true;
                    if (!_wasConnected || _runningSince == null)
                    {
                        _runningSince = ResolveConnectionRunningSince(connect);
                        App.CurrentApp.State.ConnectionRunningSince = _runningSince;
                        UiLogger.Info(
                            $"connection duration running since={_runningSince:O} state={connect.State} updatedAt={connect.UpdatedAt:O}");
                    }

                    _wasConnected = true;
                    UpdateDurationText();
                    ApplyConnectedACCDeviceTitle(connect);
                    ApplyVisualState(ConnectionVisualState.Connected, true);
                }
                else if (visualState == ConnectionVisualState.Normal)
                {
                    _isRunning = false;
                    _runningSince = null;
                    _wasConnected = false;
                    App.CurrentApp.State.ConnectionRunningSince = null;
                    _viewModel.DurationText = "00:00:00";
                    ApplyVisualState(ConnectionVisualState.Normal, true);
                }
            }

            var host = await App.CurrentApp.HostApi.GetHostStatusAsync();
            if (host != null && connect == null)
            {
                var isRunning = string.Equals(host.State, "RUNNING", StringComparison.OrdinalIgnoreCase);
                _isRunning = isRunning;
                _runningSince = isRunning ? App.CurrentApp.State.ConnectionRunningSince : null;
                _wasConnected = isRunning && _runningSince.HasValue;
                UpdateDurationText();
                ApplyVisualState(isRunning ? ConnectionVisualState.Connected : ConnectionVisualState.Normal, true);
            }
        }
        catch
        {
        }
        finally
        {
            _statusRefreshInFlight = false;
        }
    }

    private async void PrimaryActionButton_Click(object sender, RoutedEventArgs e)
    {
        var action = _isRunning ? "stop" : "start";
        var pendingState = ConnectionStatePolicy.ResolvePendingAction(_isRunning);
        await PostActionAsync(action, pendingState);
    }

    private async Task PostActionAsync(string action, ConnectionVisualState pendingState)
    {
        try
        {
            ApplyVisualState(pendingState, false);

            object? response = action switch
            {
                "start" => await App.CurrentApp.HostApi.ConnectAsync(),
                "stop" => await App.CurrentApp.HostApi.DisconnectAsync(),
                _ => await App.CurrentApp.HostApi.PostHostActionAsync(action),
            };

            var status = response switch
            {
                HostResponse<HostConnectStatusData> c => c.Status,
                HostResponse<HostStatusData> h => h.Status,
                _ => "error",
            };

            if (!string.Equals(status, "ok", StringComparison.OrdinalIgnoreCase))
            {
                App.CurrentApp.State.LastError = LocalizedStrings.Get("Connection.Error.ActionFailed");
            }

            await RefreshConnectStatusAsync();
        }
        catch
        {
            ApplyVisualState(_isRunning ? ConnectionVisualState.Connected : ConnectionVisualState.Normal, true);
        }
    }

    private async void ACCDeviceButton_Click(object sender, RoutedEventArgs e)
    {
        await LoadACCDevicesAsync(force: true);
        _viewModel.ShowServerList = true;
        _viewModel.EmptyDeviceMessageVisibility = _viewModel.ACCDevices.Count == 0 ? Visibility.Visible : Visibility.Collapsed;
    }

    private void BackToMainButton_Click(object sender, RoutedEventArgs e)
    {
        _viewModel.ShowServerList = false;
    }

    private async void ACCDeviceListView_ItemClick(object sender, ItemClickEventArgs e)
    {
        if (_deviceActionInFlight || e.ClickedItem is not ACCDeviceItem device)
        {
            return;
        }

        UiLogger.Info($"ACC UI select click sn={device.SN} code={device.DisplayCode} currentSelected={device.IsSelected}");
        _deviceActionInFlight = true;
        try
        {
            var response = await App.CurrentApp.HostApi.SelectACCDeviceAsync(device.SN);
            UiLogger.Info(
                $"ACC UI select response sn={device.SN} status={response?.Status ?? "-"} message={response?.Message ?? "-"} routeStatus={response?.Data?.RouteStatus ?? "-"} selectedSN={response?.Data?.SelectedSN ?? "-"}");
            await LoadACCDevicesAsync(force: true);
            var selected = _accDevices?.Devices?.FirstOrDefault(it => it.IsSelected);
            UiLogger.Info(
                $"ACC UI select refreshed selectedSN={selected?.SN ?? "-"} code={selected?.DisplayCode ?? "-"} routeLabel={(selected == null ? "-" : selected.RouteLabel.ToString())} routeStatus={selected?.RouteStatus ?? "-"} source={selected?.Source ?? "-"}");
        }
        catch (Exception ex)
        {
            UiLogger.Warn($"ACC UI select failed sn={device.SN} code={device.DisplayCode} err={ex.Message}", ex);
            App.CurrentApp.State.LastError = ex.Message;
        }
        finally
        {
            _deviceActionInFlight = false;
        }
    }

    private async void ResetACCDeviceButton_Click(object sender, RoutedEventArgs e)
    {
        if (_deviceActionInFlight)
        {
            return;
        }

        _deviceActionInFlight = true;
        try
        {
            var response = await App.CurrentApp.HostApi.ResetACCDeviceSelectionAsync();
            UiLogger.Info($"ACC UI reset response status={response?.Status ?? "-"} message={response?.Message ?? "-"}");
            await LoadACCDevicesAsync(force: true);
            var selected = _accDevices?.Devices?.FirstOrDefault(it => it.IsSelected);
            UiLogger.Info($"ACC UI reset refreshed selectedSN={selected?.SN ?? "-"}");
        }
        catch (Exception ex)
        {
            UiLogger.Warn($"ACC UI reset failed err={ex.Message}", ex);
            App.CurrentApp.State.LastError = ex.Message;
        }
        finally
        {
            _deviceActionInFlight = false;
        }
    }

    private void ApplyVisualState(ConnectionVisualState state, bool isEnabled)
    {
        _viewModel.IsActionEnabled = isEnabled;
        switch (state)
        {
            case ConnectionVisualState.Connecting:
                _viewModel.CenterCircleSource = "ms-appx:///Assets/ConnectCircle.svg";
                _viewModel.CenterIconSource = "ms-appx:///Assets/Connecting.svg";
                _viewModel.CenterIconVisibility = Visibility.Collapsed;
                _viewModel.CenterProgressVisibility = Visibility.Visible;
                _viewModel.IsCenterProgressActive = true;
                _viewModel.CenterActionText = LocalizedStrings.Get("Connection.Action.Connecting");
                break;
            case ConnectionVisualState.Disconnecting:
                _viewModel.CenterCircleSource = "ms-appx:///Assets/ConnectCircle.svg";
                _viewModel.CenterIconSource = "ms-appx:///Assets/Connecting.svg";
                _viewModel.CenterIconVisibility = Visibility.Collapsed;
                _viewModel.CenterProgressVisibility = Visibility.Visible;
                _viewModel.IsCenterProgressActive = true;
                _viewModel.CenterActionText = LocalizedStrings.Get("Connection.Action.Disconnecting");
                break;
            case ConnectionVisualState.Connected:
                _viewModel.CenterCircleSource = "ms-appx:///Assets/DisconnectCircle.svg";
                _viewModel.CenterIconSource = "ms-appx:///Assets/Disconnect.svg";
                _viewModel.CenterIconVisibility = Visibility.Visible;
                _viewModel.CenterProgressVisibility = Visibility.Collapsed;
                _viewModel.IsCenterProgressActive = false;
                _viewModel.CenterActionText = LocalizedStrings.Get("Connection.Action.Disconnect");
                break;
            default:
                _viewModel.CenterCircleSource = "ms-appx:///Assets/ConnectCircle.svg";
                _viewModel.CenterIconSource = "ms-appx:///Assets/Connect.svg";
                _viewModel.CenterIconVisibility = Visibility.Visible;
                _viewModel.CenterProgressVisibility = Visibility.Collapsed;
                _viewModel.IsCenterProgressActive = false;
                _viewModel.CenterActionText = LocalizedStrings.Get("Connection.Action.Connect");
                break;
        }
    }

    private void ApplyResponsiveLayout()
    {
        var pageHeight = ActualHeight;
        if (pageHeight <= 0)
        {
            return;
        }

        var available = Math.Max(220d, pageHeight - 140d);
        var circleSize = Math.Clamp(available * 0.56d, 184d, 212d);
        var timerSize = Math.Clamp(circleSize * 0.28d, 44d, 56d);

        DurationTextBlock.FontSize = timerSize;
        CenterCircleViewbox.MaxWidth = circleSize;
        CenterCircleViewbox.MaxHeight = circleSize;
    }

    private async Task LoadACCDevicesAsync(bool force = false)
    {
        if (!force && _accDevices != null)
        {
            return;
        }

        _accDevices = await App.CurrentApp.HostApi.GetACCDevicesAsync();
        ApplyACCDevicesDiff(_accDevices?.Devices ?? new List<ACCDeviceItem>());
        UpdateACCDeviceSummary();
    }

    private void ApplyACCDevicesDiff(IReadOnlyList<ACCDeviceItem> latestDevices)
    {
        var current = _viewModel.ACCDevices;
        var latestBySN = latestDevices.ToDictionary(item => item.SN, StringComparer.OrdinalIgnoreCase);

        for (var i = current.Count - 1; i >= 0; i--)
        {
            if (!latestBySN.ContainsKey(current[i].SN))
            {
                current.RemoveAt(i);
            }
        }

        for (var i = 0; i < latestDevices.Count; i++)
        {
            var latest = latestDevices[i];
            var existingIndex = FindDeviceIndex(current, latest.SN);
            if (existingIndex < 0)
            {
                current.Insert(i, latest);
                continue;
            }

            if (!AreDevicesEquivalent(current[existingIndex], latest))
            {
                current[existingIndex] = latest;
            }

            if (existingIndex != i)
            {
                current.Move(existingIndex, i);
            }
        }
    }

    private static int FindDeviceIndex(IReadOnlyList<ACCDeviceItem> devices, string sn)
    {
        for (var i = 0; i < devices.Count; i++)
        {
            if (string.Equals(devices[i].SN, sn, StringComparison.OrdinalIgnoreCase))
            {
                return i;
            }
        }

        return -1;
    }

    private static bool AreDevicesEquivalent(ACCDeviceItem left, ACCDeviceItem right)
    {
        return string.Equals(left.SN, right.SN, StringComparison.OrdinalIgnoreCase) &&
               string.Equals(left.Code, right.Code, StringComparison.Ordinal) &&
               left.IsDefault == right.IsDefault &&
               left.IsSelected == right.IsSelected &&
               string.Equals(left.Source, right.Source, StringComparison.Ordinal) &&
               string.Equals(left.RouteStatus, right.RouteStatus, StringComparison.Ordinal) &&
               left.RouteLabel == right.RouteLabel &&
               string.Equals(left.Error, right.Error, StringComparison.Ordinal);
    }

    private void UpdateACCDeviceSummary()
    {
        var devices = _accDevices?.Devices ?? new List<ACCDeviceItem>();

        _viewModel.ResetButtonVisibility = string.IsNullOrWhiteSpace(_accDevices?.SelectedSN)
            ? Visibility.Collapsed
            : Visibility.Visible;
        _viewModel.EmptyDeviceMessageVisibility = _viewModel.ACCDevices.Count == 0
            ? Visibility.Visible
            : Visibility.Collapsed;

        var current = devices.FirstOrDefault(d => d.IsSelected) ?? devices.FirstOrDefault(d => d.IsDefault);
        if (current == null)
        {
            _viewModel.ACCDeviceTitle = LocalizedStrings.Get("Connection.ACCDevice.Empty");
            return;
        }

        _viewModel.ACCDeviceTitle = current.DisplayCode;
    }

    private void ApplyConnectedACCDeviceTitle(HostConnectStatusData connect)
    {
        var title = !string.IsNullOrWhiteSpace(connect.AccGroupLabel)
            ? connect.AccGroupLabel
            : connect.AccSN;
        if (!string.IsNullOrWhiteSpace(title))
        {
            _viewModel.ACCDeviceTitle = title!;
        }
    }

    private void UpdateDurationText()
    {
        _viewModel.DurationText = _isRunning && _runningSince.HasValue
            ? $"{(DateTimeOffset.Now - _runningSince.Value):hh\\:mm\\:ss}"
            : "00:00:00";
    }

    private static DateTimeOffset? GetConnectionRunningSince(HostConnectStatusData connect)
    {
        return connect.UpdatedAt == default ? null : connect.UpdatedAt;
    }

    private static DateTimeOffset ResolveConnectionRunningSince(HostConnectStatusData connect)
    {
        var cachedSince = App.CurrentApp.State.ConnectionRunningSince;
        var hostSince = GetConnectionRunningSince(connect);
        if (hostSince.HasValue &&
            (!cachedSince.HasValue || hostSince.Value > cachedSince.Value.AddSeconds(1)))
        {
            return hostSince.Value;
        }

        return cachedSince ?? hostSince ?? DateTimeOffset.Now;
    }
}

public sealed class ConnectionViewModel : INotifyPropertyChanged
{
    private string _durationText = "00:00:00";
    private string _centerCircleSource = "ms-appx:///Assets/ConnectCircle.svg";
    private string _centerIconSource = "ms-appx:///Assets/Connect.svg";
    private string _centerActionText = LocalizedStrings.Get("Connection.Action.Connect");
    private Visibility _centerIconVisibility = Visibility.Visible;
    private Visibility _centerProgressVisibility = Visibility.Collapsed;
    private bool _isCenterProgressActive;
    private bool _isActionEnabled = true;
    private string _accDeviceTitle = LocalizedStrings.Get("Connection.ACCDevice.Empty");
    private bool _showServerList;
    private Visibility _resetButtonVisibility = Visibility.Collapsed;
    private Visibility _emptyDeviceMessageVisibility = Visibility.Collapsed;

    public ObservableCollection<ACCDeviceItem> ACCDevices { get; } = new();

    public string DurationText
    {
        get => _durationText;
        set => SetField(ref _durationText, value);
    }

    public string CenterCircleSource
    {
        get => _centerCircleSource;
        set => SetField(ref _centerCircleSource, value);
    }

    public string CenterIconSource
    {
        get => _centerIconSource;
        set => SetField(ref _centerIconSource, value);
    }

    public string CenterActionText
    {
        get => _centerActionText;
        set => SetField(ref _centerActionText, value);
    }

    public Visibility CenterIconVisibility
    {
        get => _centerIconVisibility;
        set => SetField(ref _centerIconVisibility, value);
    }

    public Visibility CenterProgressVisibility
    {
        get => _centerProgressVisibility;
        set => SetField(ref _centerProgressVisibility, value);
    }

    public bool IsCenterProgressActive
    {
        get => _isCenterProgressActive;
        set => SetField(ref _isCenterProgressActive, value);
    }

    public bool IsActionEnabled
    {
        get => _isActionEnabled;
        set => SetField(ref _isActionEnabled, value);
    }

    public string ACCDeviceTitle
    {
        get => _accDeviceTitle;
        set => SetField(ref _accDeviceTitle, value);
    }

    public bool ShowServerList
    {
        get => _showServerList;
        set
        {
            if (!SetField(ref _showServerList, value))
            {
                return;
            }

            OnPropertyChanged(nameof(MainViewVisibility));
            OnPropertyChanged(nameof(ServerListViewVisibility));
        }
    }

    public Visibility MainViewVisibility => ShowServerList ? Visibility.Collapsed : Visibility.Visible;

    public Visibility ServerListViewVisibility => ShowServerList ? Visibility.Visible : Visibility.Collapsed;

    public Visibility ResetButtonVisibility
    {
        get => _resetButtonVisibility;
        set => SetField(ref _resetButtonVisibility, value);
    }

    public Visibility EmptyDeviceMessageVisibility
    {
        get => _emptyDeviceMessageVisibility;
        set => SetField(ref _emptyDeviceMessageVisibility, value);
    }

    public event PropertyChangedEventHandler? PropertyChanged;

    private bool SetField<T>(ref T field, T value, [CallerMemberName] string? propertyName = null)
    {
        if (EqualityComparer<T>.Default.Equals(field, value))
        {
            return false;
        }

        field = value;
        OnPropertyChanged(propertyName);
        return true;
    }

    private void OnPropertyChanged([CallerMemberName] string? propertyName = null)
    {
        PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(propertyName));
    }
}
