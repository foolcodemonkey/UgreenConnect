using System.ComponentModel;
using System.Runtime.CompilerServices;
using UgreenConnect.Models;

namespace UgreenConnect.Infrastructure;

public sealed class AppState : INotifyPropertyChanged
{
    private bool _isLoggedIn;
    private bool _hostApiReady;
    private bool _hostReady;
    private bool _mqttReady;
    private bool _isHostStarting = true;
    private string _bootstrapPhase = "UI_STARTING";
    private string _serviceStatusMessage = LocalizedStrings.Get("MainWindow.Service.Starting");
    private string _hostState = "STARTING";
    private string _lastError = string.Empty;
    private string _loginNotice = string.Empty;
    private string _heartbeatStatus = "Unknown";
    private DateTimeOffset? _connectionRunningSince;
    private AccountInfo? _account;
    private HostStatusData? _hostStatus;

    public event PropertyChangedEventHandler? PropertyChanged;

    public bool IsLoggedIn
    {
        get => _isLoggedIn;
        set => SetField(ref _isLoggedIn, value);
    }

    public bool HostApiReady
    {
        get => _hostApiReady;
        set => SetField(ref _hostApiReady, value);
    }

    public bool HostReady
    {
        get => _hostReady;
        set => SetField(ref _hostReady, value);
    }

    public bool MqttReady
    {
        get => _mqttReady;
        set => SetField(ref _mqttReady, value);
    }

    public bool IsHostStarting
    {
        get => _isHostStarting;
        set => SetField(ref _isHostStarting, value);
    }

    public string BootstrapPhase
    {
        get => _bootstrapPhase;
        set => SetField(ref _bootstrapPhase, value);
    }

    public string ServiceStatusMessage
    {
        get => _serviceStatusMessage;
        set => SetField(ref _serviceStatusMessage, value);
    }

    public string HostState
    {
        get => _hostState;
        set => SetField(ref _hostState, value);
    }

    public string LastError
    {
        get => _lastError;
        set => SetField(ref _lastError, value);
    }

    public string LoginNotice
    {
        get => _loginNotice;
        set => SetField(ref _loginNotice, value);
    }

    public string HeartbeatStatus
    {
        get => _heartbeatStatus;
        set => SetField(ref _heartbeatStatus, value);
    }

    public DateTimeOffset? ConnectionRunningSince
    {
        get => _connectionRunningSince;
        set => SetField(ref _connectionRunningSince, value);
    }

    public AccountInfo? Account
    {
        get => _account;
        set => SetField(ref _account, value);
    }

    public HostStatusData? HostStatus
    {
        get => _hostStatus;
        set => SetField(ref _hostStatus, value);
    }

    private void SetField<T>(ref T field, T value, [CallerMemberName] string? name = null)
    {
        if (EqualityComparer<T>.Default.Equals(field, value))
        {
            return;
        }
        field = value;
        PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(name));
    }
}


