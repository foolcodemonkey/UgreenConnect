using Microsoft.UI.Xaml;
using UgreenConnect.Infrastructure;
using UgreenConnect.Services;
using System;
using System.Threading.Tasks;
using Microsoft.UI.Dispatching;

namespace UgreenConnect;

public partial class App : Application
{
    private Window? _window;
    private readonly HostBootstrapService _hostBootstrap;

    public static App CurrentApp => (App)Current;
    public AppState State { get; }
    public SecretStoreService SecretStore { get; }
    public WindowsInstallMetadataService InstallMetadata { get; }
    public HostBootstrapService HostBootstrap => _hostBootstrap;
    public HostApiClient HostApi { get; }
    public AuthService Auth { get; }
    public PasswordCryptoService PasswordCrypto { get; }
    public LoginContextService LoginContext { get; }
    public SavedLoginStoreService SavedLoginStore { get; }
    public LanguagePreferencesService LanguagePreferences { get; }
    public HostStatusMonitorService HostStatusMonitor { get; }
    public SessionHeartbeatService SessionHeartbeat { get; }

    public App()
    {
        UiLogger.Info("UI app ctor: initializing language preferences");
        LanguagePreferences = new LanguagePreferencesService();
        LanguagePreferences.Initialize();
        UiLogger.Info("UI app ctor: language preferences initialized");

        UiLogger.Info("UI app ctor: InitializeComponent begin");
        InitializeComponent();
        UiLogger.Info("UI app ctor: InitializeComponent completed");
        UiLogger.Debug($"UI debug logging enabled via ugreenconnect-logging.json debugEnabled={UnifiedLoggingConfig.DebugEnabled}");
        UiLogger.Info("UI app ctor start");
        State = new AppState();
        UiLogger.Info("UI app ctor: AppState created");
        SecretStore = new SecretStoreService();
        InstallMetadata = new WindowsInstallMetadataService();
        var hostSecret = SecretStore.LoadHostApiSecret();
        _hostBootstrap = new HostBootstrapService("http://127.0.0.1:19090", hostSecret);
        HostApi = new HostApiClient("http://127.0.0.1:19090", hostSecret);
        PasswordCrypto = new PasswordCryptoService();
        LoginContext = new LoginContextService(HostApi);
        SavedLoginStore = new UgreenConnect.Services.SavedLoginStoreService();
        Auth = new AuthService(HostApi, State);
        var dispatcherQueue = DispatcherQueue.GetForCurrentThread()
            ?? throw new InvalidOperationException("UI DispatcherQueue is not available.");
        HostStatusMonitor = new HostStatusMonitorService(HostApi, State, dispatcherQueue);
        SessionHeartbeat = new SessionHeartbeatService(Auth, State, dispatcherQueue);
        UiLogger.Info("UI app ctor: services initialized");

        UnhandledException += (_, e) =>
        {
            UiLogger.Error("Application unhandled exception", e.Exception);
        };

        AppDomain.CurrentDomain.UnhandledException += (_, e) =>
            UiLogger.Error("AppDomain unhandled exception", e.ExceptionObject as Exception);
        AppDomain.CurrentDomain.ProcessExit += (_, _) =>
        {
            HostStatusMonitor.Stop();
            SessionHeartbeat.Stop();
            UiLogger.Info("AppDomain process exit");
        };
        TaskScheduler.UnobservedTaskException += (_, e) =>
        {
            UiLogger.Error("TaskScheduler unobserved task exception", e.Exception);
            e.SetObserved();
        };
    }

    protected override void OnLaunched(LaunchActivatedEventArgs args)
    {
        UiLogger.Info("UI OnLaunched enter");
        try
        {
            UiLogger.Info("MainWindow create begin");
            _window = new MainWindow();
            UiLogger.Info("MainWindow created");
            _window.Activate();
            UiLogger.Info("MainWindow activated");
        }
        catch (Exception ex)
        {
            UiLogger.Error("MainWindow launch failed", ex);
            throw;
        }

        _ = BootstrapHostInBackgroundAsync();
        HostStatusMonitor.Start();
        SessionHeartbeat.Start();
    }

    public MainWindow? GetMainWindow()
    {
        return _window as MainWindow;
    }

    public void RecreateMainWindow(string? initialMainTag = null)
    {
        var previousWindow = _window as MainWindow;
        previousWindow?.PrepareForReload();

        _window = new MainWindow(initialMainTag ?? previousWindow?.CurrentMainTag ?? "connection");
        _window.Activate();
        previousWindow?.Close();
    }

    private async Task BootstrapHostInBackgroundAsync()
    {
        State.IsHostStarting = true;
        State.HostApiReady = false;
        State.HostReady = false;
        State.MqttReady = false;
        State.BootstrapPhase = "HOST_STARTING";
        State.ServiceStatusMessage = LocalizedStrings.Get("MainWindow.Service.Starting");

        try
        {
            UiLogger.Info("Host bootstrap start");
            var hostAliveObserved = await _hostBootstrap.EnsureHostRunningAsync();
            if (hostAliveObserved)
            {
                UiLogger.Info("Host bootstrap alive");
                State.HostApiReady = true;
                State.BootstrapPhase = "HOST_API_READY";
                State.ServiceStatusMessage = LocalizedStrings.Get("MainWindow.Service.SyncingState");
            }
            else
            {
                UiLogger.Info("Host process started, waiting for API alive");
                State.HostApiReady = false;
                State.BootstrapPhase = "HOST_PROCESS_STARTED";
                State.ServiceStatusMessage = LocalizedStrings.Get("MainWindow.Service.WaitingHostApi");
            }
        }
        catch (Exception ex)
        {
            UiLogger.Warn("Host bootstrap failed", ex);
            State.IsHostStarting = false;
            State.HostApiReady = false;
            State.HostReady = false;
            State.MqttReady = false;
            State.BootstrapPhase = "HOST_LAUNCH_FAILED";
            State.LastError = ex.Message;
            State.ServiceStatusMessage = LocalizedStrings.Get("MainWindow.Service.HostStartFailed");
        }
    }
}
