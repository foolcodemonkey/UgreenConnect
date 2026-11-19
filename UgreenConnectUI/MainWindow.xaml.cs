using Microsoft.UI.Dispatching;
using System.IO;
using Microsoft.UI.Windowing;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using UgreenConnect.Infrastructure;
using UgreenConnect.Pages;
using System.Runtime.InteropServices;
using Windows.Graphics;
using WinRT.Interop;

namespace UgreenConnect;

public sealed partial class MainWindow : Window
{
    private readonly string _initialMainTag;
    private ShellMode _currentShellMode = ShellMode.Login;

    private const int LoginWidth = 366;
    private const int LoginHeight = 510;
    private const int MainWidth = 816;
    private const int ShellHeight = 557;
    private const int CustomTitleBarHeight = 48;

    private IntPtr _hWnd;
    private IntPtr _oldWndProc = IntPtr.Zero;
    private WndProcDelegate? _newWndProcDelegate;
    private double _lastRasterizationScale = 1.0;
    private bool _logoutInProgress;
    private bool _isReloading;
    private bool _isWindowClosing;
    private bool _shellModeApplied;
    private readonly CancellationTokenSource _windowLifetimeCts = new();

    private delegate IntPtr WndProcDelegate(IntPtr hWnd, uint msg, UIntPtr wParam, IntPtr lParam);

    public AppState AppState => App.CurrentApp.State;

    public string CurrentMainTag { get; private set; } = "connection";

    private bool IsWindowInactive => _isWindowClosing || _windowLifetimeCts.IsCancellationRequested || _hWnd == IntPtr.Zero;

    private bool CanUseWindowResources => !IsWindowInactive;

    public MainWindow(string initialMainTag = "connection")
    {
        _initialMainTag = string.IsNullOrWhiteSpace(initialMainTag) ? "connection" : initialMainTag;
        try
        {
            UiLogger.Info("MainWindow ctor: InitializeComponent begin");
            InitializeComponent();
            UiLogger.Info("MainWindow ctor: InitializeComponent completed");
            InitializeNavLabels();

            _hWnd = WindowNative.GetWindowHandle(this);
            _lastRasterizationScale = Content?.XamlRoot?.RasterizationScale ?? 1.0;
            UiLogger.Info($"MainWindow ctor: hwnd acquired={_hWnd != IntPtr.Zero} scale={_lastRasterizationScale}");

            try
            {
                ExtendsContentIntoTitleBar = true;
                AppWindow.TitleBar.ExtendsContentIntoTitleBar = true;
                AppWindow.TitleBar.PreferredHeightOption = TitleBarHeightOption.Tall;
                if (File.Exists("Assets/AppIcon.ico"))
                {
                    AppWindow.SetIcon("Assets/AppIcon.ico");
                }
                else
                {
                    UiLogger.Warn("MainWindow icon missing: Assets/AppIcon.ico");
                }
            }
            catch (Exception ex)
            {
                UiLogger.Warn("TitleBar/Icon init failed", ex);
                // 避免标题栏/图标初始化异常直接导致进程崩溃。
            }

            try
            {
                ConfigureWindowBehavior();
                ApplyWin32CaptionStyle();
                HookWindowProc();
                ApplyShellMode(ShellMode.Login);
                UpdateTitleBarDragRegion();
                UiLogger.Info("MainWindow ctor: window behavior initialized");
            }
            catch (Exception ex)
            {
                UiLogger.Warn("Window behavior/Win32 hook init failed", ex);
                // 避免窗口 Win32 样式与 Hook 初始化异常导致启动崩溃。
            }

            AppState.PropertyChanged += AppState_PropertyChanged;
            AppWindow.Changed += AppWindow_Changed;
            Closed += MainWindow_Closed;
            UiLogger.Info("MainWindow ctor: event handlers attached");

            var initializeQueued = DispatcherQueue.TryEnqueue(async () => await InitializeAsync());
            UiLogger.Info($"MainWindow ctor: InitializeAsync queued={initializeQueued}");
        }
        catch (Exception ex)
        {
            UiLogger.Error("MainWindow ctor failed", ex);
            throw;
        }
    }

    private async Task InitializeAsync()
    {
        var ct = _windowLifetimeCts.Token;
        if (IsWindowInactive)
        {
            return;
        }

        try
        {
            UiLogger.Info("InitializeAsync: Start");
            UiLogger.Info("InitializeAsync: Navigating to LoginPage");
            LoginFrame.Navigate(typeof(LoginPage));
            UiLogger.Info("InitializeAsync: LoginPage navigated successfully");
            if (IsWindowInactive)
            {
                return;
            }

            UiLogger.Info($"InitializeAsync: Calling NavigateMain('{_initialMainTag}')");
            NavigateMain(_initialMainTag);
            UiLogger.Info("InitializeAsync: NavigateMain completed");
            if (IsWindowInactive)
            {
                return;
            }

            UiLogger.Info("InitializeAsync: Initializing login state");
            await TryInitLoginStateAsync(ct);
            UiLogger.Info("InitializeAsync: Login state initialized");
            if (IsWindowInactive)
            {
                return;
            }

            UiLogger.Info("InitializeAsync: Refreshing host status");
            await App.CurrentApp.HostStatusMonitor.RefreshOnceAsync(ct);
            UiLogger.Info("InitializeAsync: Host status refreshed");

            UiLogger.Info("InitializeAsync: All done");
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
        }
        catch (Exception ex)
        {
            UiLogger.Error("InitializeAsync failed", ex);
            throw;
        }
    }

    private void AppState_PropertyChanged(object? sender, System.ComponentModel.PropertyChangedEventArgs e)
    {
        if (e.PropertyName == nameof(AppState.IsLoggedIn))
        {
            DispatcherQueue.TryEnqueue(() =>
            {
                if (IsWindowInactive)
                {
                    return;
                }

                ApplyShellMode(AppState.IsLoggedIn ? ShellMode.Main : ShellMode.Login);
                UpdateUserDisplay();
            });
        }
        else if (e.PropertyName == nameof(AppState.Account))
        {
            DispatcherQueue.TryEnqueue(() =>
            {
                if (IsWindowInactive)
                {
                    return;
                }

                UpdateUserDisplay();
            });
        }
    }

    private void NavigateMain(string tag)
    {
        if (IsWindowInactive)
        {
            return;
        }

        try
        {
            UiLogger.Info($"NavigateMain: tag={tag}");
            if (string.Equals(CurrentMainTag, tag, StringComparison.OrdinalIgnoreCase) &&
                MainFrame.Content != null)
            {
                SetActiveMainTab(tag);
                UiLogger.Info($"NavigateMain: skipped duplicate navigation for {tag}");
                return;
            }

            switch (tag)
            {
                case "connection":
                    UiLogger.Info("NavigateMain: Navigating to ConnectionPage");
                    MainFrame.Navigate(typeof(ConnectionPage));
                    break;
                case "password":
                    MainFrame.Navigate(typeof(PasswordPage));
                    break;
                case "contact":
                    MainFrame.Navigate(typeof(ContactPage));
                    break;
                case "settings":
                    MainFrame.Navigate(typeof(SettingsPage));
                    break;
                default:
                    MainFrame.Navigate(typeof(ConnectionPage));
                    tag = "connection";
                    break;
            }

            CurrentMainTag = tag;
            SetActiveMainTab(tag);
            UiLogger.Info($"NavigateMain: Completed for {tag}");
        }
        catch (Exception ex)
        {
            UiLogger.Error($"NavigateMain failed for {tag}", ex);
            throw;
        }
    }

    private void SetActiveMainTab(string tag)
    {
        ApplyNavButtonState(ConnectionNavButton, ConnectionNavLabel, ConnectionNavIndicator, string.Equals(tag, "connection", StringComparison.OrdinalIgnoreCase));
        ApplyNavButtonState(PasswordNavButton, PasswordNavLabel, PasswordNavIndicator, string.Equals(tag, "password", StringComparison.OrdinalIgnoreCase));
        ApplyNavButtonState(ContactNavButton, ContactNavLabel, ContactNavIndicator, string.Equals(tag, "contact", StringComparison.OrdinalIgnoreCase));
        ApplyNavButtonState(SettingsNavButton, SettingsNavLabel, SettingsNavIndicator, string.Equals(tag, "settings", StringComparison.OrdinalIgnoreCase));
    }

    private void InitializeNavLabels()
    {
        SetNavLabel(ConnectionNavButton, ConnectionNavLabel, ConnectionNavIndicator, "MainWindow_ConnectionNavButton_Content");
        SetNavLabel(PasswordNavButton, PasswordNavLabel, PasswordNavIndicator, "MainWindow_PasswordNavButton_Content");
        SetNavLabel(ContactNavButton, ContactNavLabel, ContactNavIndicator, "MainWindow_ContactNavButton_Content");
        SetNavLabel(SettingsNavButton, SettingsNavLabel, SettingsNavIndicator, "MainWindow_SettingsNavButton_Content");
    }

    private static void SetNavLabel(Button button, TextBlock label, Border indicator, string resourceKey)
    {
        label.Text = LocalizedStrings.Get(resourceKey);
        Microsoft.UI.Xaml.Automation.AutomationProperties.SetName(button, label.Text);
        label.SizeChanged += (_, _) => SyncNavIndicatorWidth(label, indicator);
        SyncNavIndicatorWidth(label, indicator);
    }

    private static void SyncNavIndicatorWidth(TextBlock label, Border indicator)
    {
        if (label.ActualWidth > 0)
        {
            indicator.Width = label.ActualWidth;
        }
    }

    private static void ApplyNavButtonState(Button button, TextBlock label, Border indicator, bool active)
    {
        button.Background = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0x00, 0x00, 0x00, 0x00));
        SyncNavIndicatorWidth(label, indicator);
        indicator.Visibility = active ? Visibility.Visible : Visibility.Collapsed;

        if (active)
        {
            label.Foreground = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.White);
        }
        else
        {
            label.Foreground = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0xD9, 0xFF, 0xFF, 0xFF));
        }

        label.FontWeight = Microsoft.UI.Text.FontWeights.Normal;
    }

    private void ConnectionNavButton_Click(object sender, RoutedEventArgs e) => NavigateTo("connection");

    private void PasswordNavButton_Click(object sender, RoutedEventArgs e) => NavigateTo("password");

    private void ContactNavButton_Click(object sender, RoutedEventArgs e) => NavigateTo("contact");

    private void SettingsNavButton_Click(object sender, RoutedEventArgs e) => NavigateTo("settings");

    private void ConfigureWindowBehavior()
    {
        if (AppWindow.Presenter is OverlappedPresenter p)
        {
            p.IsMaximizable = false;
            p.IsMinimizable = true;
            p.IsResizable = false;
            p.SetBorderAndTitleBar(true, false);
        }
    }

    private void ApplyWin32CaptionStyle()
    {
        if (!CanUseWindowResources)
        {
            return;
        }

        var style = GetWindowLongPtr(_hWnd, GWL_STYLE).ToInt64();
        style |= WS_MINIMIZEBOX;
        style |= WS_SYSMENU;
        style &= ~WS_MAXIMIZEBOX;
        style &= ~WS_THICKFRAME;

        SetWindowLongPtr(_hWnd, GWL_STYLE, new IntPtr(style));
        SetWindowPos(
            _hWnd,
            IntPtr.Zero,
            0,
            0,
            0,
            0,
            SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE | SWP_FRAMECHANGED);
    }

    private void HookWindowProc()
    {
        if (_hWnd == IntPtr.Zero || _oldWndProc != IntPtr.Zero)
        {
            return;
        }

        _newWndProcDelegate = WndProc;
        var newWndProcPtr = Marshal.GetFunctionPointerForDelegate(_newWndProcDelegate);
        _oldWndProc = SetWindowLongPtr(_hWnd, GWLP_WNDPROC, newWndProcPtr);
    }

    private void UnhookWindowProc()
    {
        if (_hWnd == IntPtr.Zero || _oldWndProc == IntPtr.Zero)
        {
            return;
        }

        SetWindowLongPtr(_hWnd, GWLP_WNDPROC, _oldWndProc);
        _oldWndProc = IntPtr.Zero;
        _newWndProcDelegate = null;
    }

    private void BeginWindowClose()
    {
        if (_isWindowClosing)
        {
            return;
        }

        _isWindowClosing = true;
        _windowLifetimeCts.Cancel();
        AppState.PropertyChanged -= AppState_PropertyChanged;
        AppWindow.Changed -= AppWindow_Changed;
        Closed -= MainWindow_Closed;
        UnhookWindowProc();
    }

    private void UpdateTitleBarDragRegion()
    {
        if (!CanUseWindowResources)
        {
            return;
        }

        var scale = Content?.XamlRoot?.RasterizationScale ?? 1.0;
        var height = Math.Max(1, (int)Math.Round(CustomTitleBarHeight * scale));
        var width = AppWindow.Size.Width;

        const int customButtonsWidth = 72;
        var dragX = 0;
        var dragWidth = Math.Max(1, width - (int)Math.Round(customButtonsWidth * scale));

        AppWindow.TitleBar.SetDragRectangles(
            [new RectInt32(dragX, 0, dragWidth, height)]);
    }

    public void ApplyShellMode(ShellMode mode)
    {
        if (IsWindowInactive)
        {
            return;
        }

        if (_shellModeApplied && _currentShellMode == mode)
        {
            return;
        }

        _currentShellMode = mode;
        _shellModeApplied = true;
        if (mode == ShellMode.Login)
        {
            LoginRoot.Visibility = Visibility.Visible;
            MainRoot.Visibility = Visibility.Collapsed;
            SetTitleBar(LoginDragBar);
            ApplyWindowBounds(LoginWidth, LoginHeight, true);
            AppWindow.Title = LocalizedStrings.Get("App.Title.Login");
        }
        else
        {
            LoginRoot.Visibility = Visibility.Collapsed;
            MainRoot.Visibility = Visibility.Visible;
            SetTitleBar(MainDragBar);
            ApplyWindowBounds(MainWidth, ShellHeight, true);
            AppWindow.Title = LocalizedStrings.Get("App.Title.Main");
        }
    }

    public void NavigateTo(string tag)
    {
        if (IsWindowInactive)
        {
            return;
        }

        if (string.Equals(tag, "login", StringComparison.OrdinalIgnoreCase))
        {
            if (_currentShellMode != ShellMode.Login)
            {
                ApplyShellMode(ShellMode.Login);
            }
            if (LoginFrame.Content is not LoginPage)
            {
                LoginFrame.Navigate(typeof(LoginPage));
            }
            else if (LoginFrame.Content is LoginPage loginPage)
            {
                loginPage.PrepareForLoginDisplay();
            }
            return;
        }

        if (!AppState.IsLoggedIn)
        {
            if (_currentShellMode != ShellMode.Login)
            {
                ApplyShellMode(ShellMode.Login);
            }
            if (LoginFrame.Content is not LoginPage)
            {
                LoginFrame.Navigate(typeof(LoginPage));
            }
            else if (LoginFrame.Content is LoginPage loginPage)
            {
                loginPage.PrepareForLoginDisplay();
            }
            return;
        }

        if (_currentShellMode != ShellMode.Main)
        {
            ApplyShellMode(ShellMode.Main);
        }
        NavigateMain(tag);
    }

    private void AppWindow_Changed(AppWindow sender, AppWindowChangedEventArgs args)
    {
        if (!CanUseWindowResources)
        {
            return;
        }

        var currentScale = Content?.XamlRoot?.RasterizationScale ?? _lastRasterizationScale;
        var dpiScaleChanged = Math.Abs(currentScale - _lastRasterizationScale) > 0.001;
        if (dpiScaleChanged)
        {
            _lastRasterizationScale = currentScale;
        }

        // Re-apply shell constraints when display/scaling or presenter state changes.
        if (args.DidPresenterChange || args.DidSizeChange)
        {
            ApplyWindowBounds(
                _currentShellMode == ShellMode.Login ? LoginWidth : MainWidth,
                _currentShellMode == ShellMode.Login ? LoginHeight : ShellHeight,
                dpiScaleChanged);
            ApplyWin32CaptionStyle();
            UpdateTitleBarDragRegion();
        }
    }

    private void ApplyWindowBounds(int dipWidth, int dipHeight, bool center)
    {
        if (!CanUseWindowResources)
        {
            return;
        }

        var scale = Content?.XamlRoot?.RasterizationScale ?? 1.0;
        var pixelWidth = Math.Max(1, (int)Math.Round(dipWidth * scale));
        var pixelHeight = Math.Max(1, (int)Math.Round(dipHeight * scale));
        AppWindow.Resize(new SizeInt32(pixelWidth, pixelHeight));
        if (center)
        {
            CenterWindow(pixelWidth, pixelHeight);
        }
    }

    private void CenterWindow(int width, int height)
    {
        if (!CanUseWindowResources)
        {
            return;
        }

        var monitor = MonitorFromWindow(_hWnd, MONITOR_DEFAULTTONEAREST);
        if (monitor == IntPtr.Zero)
        {
            return;
        }

        var monitorInfo = new MONITORINFO { cbSize = Marshal.SizeOf<MONITORINFO>() };
        if (!GetMonitorInfo(monitor, ref monitorInfo))
        {
            return;
        }

        var workWidth = monitorInfo.rcWork.Right - monitorInfo.rcWork.Left;
        var workHeight = monitorInfo.rcWork.Bottom - monitorInfo.rcWork.Top;
        var x = monitorInfo.rcWork.Left + Math.Max(0, (workWidth - width) / 2);
        var y = monitorInfo.rcWork.Top + Math.Max(0, (workHeight - height) / 2);
        AppWindow.Move(new PointInt32(x, y));
    }

    private async Task TryInitLoginStateAsync(CancellationToken ct)
    {
        if (IsWindowInactive)
        {
            return;
        }

        if (!AppState.HostApiReady)
        {
            AppState.IsLoggedIn = false;
            if (IsWindowInactive)
            {
                return;
            }

            UpdateUserDisplay();
            ApplyShellMode(ShellMode.Login);
            return;
        }

        try
        {
            await App.CurrentApp.Auth.RefreshAccountAsync(ct);
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            return;
        }
        catch
        {
            AppState.IsLoggedIn = false;
        }

        if (IsWindowInactive)
        {
            return;
        }

        UpdateUserDisplay();
        ApplyShellMode(AppState.IsLoggedIn ? ShellMode.Main : ShellMode.Login);
    }

    private void MinimizeButton_Click(object sender, RoutedEventArgs e)
    {
        if (AppWindow.Presenter is OverlappedPresenter p)
        {
            p.Minimize();
        }
    }

    private void CloseButton_Click(object sender, RoutedEventArgs e)
    {
        BeginWindowClose();
        Close();
    }

    private async void ExitButton_Click(object sender, RoutedEventArgs e)
    {
        await ConfirmAndLogoutAsync();
    }

    public async Task<bool> ConfirmAndLogoutAsync()
    {
        return await LogoutAndNavigateToLoginAsync(requireConfirmation: true);
    }

    public async Task<bool> LogoutAndNavigateToLoginAsync(
        bool requireConfirmation,
        string? loginNotice = null,
        bool forceLocalLogout = false,
        bool showCleanupWarning = true)
    {
        if (_logoutInProgress)
        {
            return false;
        }

        if (requireConfirmation)
        {
            var confirmed = await ShowLogoutConfirmDialogAsync();
            if (!confirmed)
            {
                return false;
            }
        }

        try
        {
            _logoutInProgress = true;
            var logout = await App.CurrentApp.Auth.LogoutAsync();
            if (!logout.Success)
            {
                if (!forceLocalLogout)
                {
                    await ShowErrorDialogAsync(logout.Message);
                    return false;
                }

                UiLogger.Warn($"forced logout continuing after logout failure: {logout.Message}");
                ForceLocalLogoutState();
            }

            string? cleanupWarning = null;
            try
            {
                await App.CurrentApp.HostApi.DisconnectAsync();
            }
            catch (Exception ex)
            {
                cleanupWarning = ex.Message;
                UiLogger.Warn("logout disconnect cleanup failed", ex);
            }

            if (forceLocalLogout)
            {
                ForceLocalLogoutState();
            }

            AppState.LoginNotice = loginNotice ?? string.Empty;
            NavigateTo("login");
            UpdateUserDisplay();
            if (showCleanupWarning && !string.IsNullOrWhiteSpace(cleanupWarning))
            {
                await ShowErrorDialogAsync(LocalizedStrings.Format("MainWindow.LogoutDialog.CleanupWarning", cleanupWarning));
            }
            return true;
        }
        finally
        {
            _logoutInProgress = false;
        }
    }

    private void ForceLocalLogoutState()
    {
        AppState.IsLoggedIn = false;
        AppState.Account = null;
        AppState.ConnectionRunningSince = null;
        AppState.LastError = string.Empty;
    }

    private async Task<bool> ShowLogoutConfirmDialogAsync()
    {
        bool confirmed = false;
        ContentDialog? dialog = null;

        var cancelButton = new Button
        {
            Content = LocalizedStrings.Get("MainWindow.LogoutDialog.Cancel"),
            Width = 78,
            Height = 30,
            MinWidth = 0,
            MinHeight = 0,
            Margin = new Thickness(0),
            Padding = new Thickness(16, 0, 16, 0),
            Background = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.Transparent),
            Foreground = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0xFF, 0x2B, 0x2F, 0x36)),
            BorderThickness = new Thickness(0),
            CornerRadius = new CornerRadius(6),
            FontSize = 12,
        };
        cancelButton.Resources["ButtonBackgroundPointerOver"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0x08, 0x00, 0x00, 0x00));
        cancelButton.Resources["ButtonBackgroundPressed"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0x10, 0x00, 0x00, 0x00));
        cancelButton.Resources["ButtonForegroundPointerOver"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0xFF, 0x1E, 0x23, 0x2B));
        cancelButton.Resources["ButtonForegroundPressed"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0xFF, 0x1E, 0x23, 0x2B));
        cancelButton.Resources["ButtonBorderBrushPointerOver"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.Transparent);
        cancelButton.Resources["ButtonBorderBrushPressed"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.Transparent);
        cancelButton.Click += (_, _) => dialog?.Hide();

        var confirmButton = new Button
        {
            Content = LocalizedStrings.Get("MainWindow.LogoutDialog.Confirm"),
            Width = 78,
            Height = 30,
            MinWidth = 0,
            MinHeight = 0,
            Margin = new Thickness(0),
            Padding = new Thickness(16, 0, 16, 0),
            Background = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0xFF, 0x2F, 0x63, 0xF6)),
            Foreground = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.White),
            BorderThickness = new Thickness(0),
            CornerRadius = new CornerRadius(6),
            FontSize = 12,
            FontWeight = Microsoft.UI.Text.FontWeights.SemiBold,
        };
        confirmButton.Resources["ButtonBackgroundPointerOver"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0xFF, 0x3C, 0x71, 0xFF));
        confirmButton.Resources["ButtonBackgroundPressed"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0xFF, 0x24, 0x55, 0xD8));
        confirmButton.Resources["ButtonForegroundPointerOver"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.White);
        confirmButton.Resources["ButtonForegroundPressed"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.White);
        confirmButton.Resources["ButtonBorderBrushPointerOver"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.Transparent);
        confirmButton.Resources["ButtonBorderBrushPressed"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.Transparent);
        confirmButton.Click += (_, _) =>
        {
            confirmed = true;
            dialog?.Hide();
        };

        var contentGrid = new Grid
        {
            Width = 232,
            Height = 98,
            Margin = new Thickness(0),
            RowDefinitions =
            {
                new RowDefinition { Height = GridLength.Auto },
                new RowDefinition { Height = new GridLength(6) },
                new RowDefinition { Height = GridLength.Auto },
                new RowDefinition { Height = new GridLength(1, GridUnitType.Star) },
                new RowDefinition { Height = GridLength.Auto },
            }
        };

        var shell = new Border
        {
            Width = 288,
            MinHeight = 142,
            CornerRadius = new CornerRadius(7),
            Padding = new Thickness(28, 22, 28, 22),
            Background = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.White),
            Child = contentGrid,
        };

        var title = new TextBlock
        {
            Text = LocalizedStrings.Get("MainWindow.LogoutDialog.Title"),
            FontSize = 18,
            FontWeight = Microsoft.UI.Text.FontWeights.SemiBold,
            Foreground = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0xFF, 0x12, 0x16, 0x1D)),
        };
        Grid.SetRow(title, 0);
        contentGrid.Children.Add(title);

        var message = new TextBlock
        {
            Text = LocalizedStrings.Get("MainWindow.LogoutDialog.Message"),
            FontSize = 12,
            Foreground = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0xFF, 0x69, 0x71, 0x7D)),
            TextWrapping = TextWrapping.Wrap,
        };
        Grid.SetRow(message, 2);
        contentGrid.Children.Add(message);

        var actionRow = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            HorizontalAlignment = HorizontalAlignment.Right,
            Spacing = 12,
        };
        actionRow.Children.Add(cancelButton);
        actionRow.Children.Add(confirmButton);
        Grid.SetRow(actionRow, 4);
        contentGrid.Children.Add(actionRow);

        dialog = new ContentDialog
        {
            XamlRoot = Content.XamlRoot,
            DefaultButton = ContentDialogButton.None,
            Content = shell,
        };
        dialog.Resources["ContentDialogMaxWidth"] = 288d;
        dialog.Resources["ContentDialogPadding"] = new Thickness(0);
        dialog.Resources["ContentDialogBackground"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.Transparent);
        dialog.Resources["ContentDialogBorderBrush"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.Colors.Transparent);
        dialog.Resources["ContentDialogOverlayBackground"] = new Microsoft.UI.Xaml.Media.SolidColorBrush(Microsoft.UI.ColorHelper.FromArgb(0x80, 0x00, 0x00, 0x00));

        await dialog.ShowAsync();
        return confirmed;
    }

    private async Task ShowErrorDialogAsync(
        string message,
        string? title = null,
        string? fallbackMessage = null)
    {
        var dialog = new ContentDialog
        {
            Title = string.IsNullOrWhiteSpace(title) ? LocalizedStrings.Get("MainWindow.LogoutDialog.ErrorTitle") : title,
            Content = string.IsNullOrWhiteSpace(message)
                ? (string.IsNullOrWhiteSpace(fallbackMessage) ? LocalizedStrings.Get("MainWindow.LogoutDialog.ErrorFallback") : fallbackMessage)
                : message,
            CloseButtonText = LocalizedStrings.Get("MainWindow.LogoutDialog.Confirm"),
            XamlRoot = Content.XamlRoot,
        };
        await dialog.ShowAsync();
    }

    private void UpdateUserDisplay()
    {
        UserNameTextBlock.Text = AccountDisplay.GetDisplayName(AppState.Account);
    }

    private IntPtr WndProc(IntPtr hWnd, uint msg, UIntPtr wParam, IntPtr lParam)
    {
        if (msg == WM_DESTROY || msg == WM_NCDESTROY)
        {
            _isWindowClosing = true;
        }

        if (!_isWindowClosing && msg == WM_DPICHANGED)
        {
            ApplySuggestedWindowRect(lParam);
            DispatcherQueue.TryEnqueue(() =>
            {
                if (!CanUseWindowResources)
                {
                    return;
                }

                _lastRasterizationScale = Content?.XamlRoot?.RasterizationScale ?? _lastRasterizationScale;
                ApplyWindowBounds(
                    _currentShellMode == ShellMode.Login ? LoginWidth : MainWidth,
                    _currentShellMode == ShellMode.Login ? LoginHeight : ShellHeight,
                    true);
                UpdateTitleBarDragRegion();
            });
        }

        if (msg == WM_SYSCOMMAND && (((uint)wParam & 0xFFF0) == SC_MAXIMIZE))
        {
            return (IntPtr)1;
        }

        if (msg == WM_NCLBUTTONDBLCLK && (uint)wParam == HTCAPTION)
        {
            return (IntPtr)1;
        }

        return _oldWndProc != IntPtr.Zero
            ? CallWindowProc(_oldWndProc, hWnd, msg, wParam, lParam)
            : DefWindowProc(hWnd, msg, wParam, lParam);
    }

    private void MainWindow_Closed(object sender, WindowEventArgs args)
    {
        UiLogger.Info($"MainWindow closed: reloading={_isReloading}");
        BeginWindowClose();
    }

    public void PrepareForReload()
    {
        _isReloading = true;
        BeginWindowClose();
    }

    private const int GWL_STYLE = -16;
    private const int GWLP_WNDPROC = -4;

    private const long WS_MAXIMIZEBOX = 0x00010000L;
    private const long WS_MINIMIZEBOX = 0x00020000L;
    private const long WS_THICKFRAME = 0x00040000L;
    private const long WS_SYSMENU = 0x00080000L;

    private const uint WM_SYSCOMMAND = 0x0112;
    private const uint WM_NCLBUTTONDBLCLK = 0x00A3;
    private const uint WM_DPICHANGED = 0x02E0;
    private const uint WM_DESTROY = 0x0002;
    private const uint WM_NCDESTROY = 0x0082;
    private const uint SC_MAXIMIZE = 0xF030;
    private const uint HTCAPTION = 0x0002;
    private const uint MONITOR_DEFAULTTONEAREST = 0x00000002;

    private const uint SWP_NOSIZE = 0x0001;
    private const uint SWP_NOMOVE = 0x0002;
    private const uint SWP_NOZORDER = 0x0004;
    private const uint SWP_NOACTIVATE = 0x0010;
    private const uint SWP_FRAMECHANGED = 0x0020;

    [DllImport("user32.dll", EntryPoint = "CallWindowProcW")]
    private static extern IntPtr CallWindowProc(
        IntPtr lpPrevWndFunc,
        IntPtr hWnd,
        uint msg,
        UIntPtr wParam,
        IntPtr lParam);

    [DllImport("user32.dll", EntryPoint = "DefWindowProcW")]
    private static extern IntPtr DefWindowProc(
        IntPtr hWnd,
        uint msg,
        UIntPtr wParam,
        IntPtr lParam);

    [DllImport("user32.dll", EntryPoint = "GetWindowLongW", SetLastError = true)]
    private static extern int GetWindowLong32(IntPtr hWnd, int nIndex);

    [DllImport("user32.dll", EntryPoint = "GetWindowLongPtrW", SetLastError = true)]
    private static extern IntPtr GetWindowLongPtr64(IntPtr hWnd, int nIndex);

    [DllImport("user32.dll", EntryPoint = "SetWindowLongW", SetLastError = true)]
    private static extern int SetWindowLong32(IntPtr hWnd, int nIndex, int dwNewLong);

    [DllImport("user32.dll", EntryPoint = "SetWindowLongPtrW", SetLastError = true)]
    private static extern IntPtr SetWindowLongPtr64(IntPtr hWnd, int nIndex, IntPtr dwNewLong);

    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool SetWindowPos(
        IntPtr hWnd,
        IntPtr hWndInsertAfter,
        int x,
        int y,
        int cx,
        int cy,
        uint uFlags);

    [DllImport("user32.dll")]
    private static extern IntPtr MonitorFromWindow(IntPtr hwnd, uint dwFlags);

    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool GetMonitorInfo(IntPtr hMonitor, ref MONITORINFO lpmi);

    private static IntPtr GetWindowLongPtr(IntPtr hWnd, int nIndex)
    {
        return IntPtr.Size == 8
            ? GetWindowLongPtr64(hWnd, nIndex)
            : new IntPtr(GetWindowLong32(hWnd, nIndex));
    }

    private static IntPtr SetWindowLongPtr(IntPtr hWnd, int nIndex, IntPtr newLong)
    {
        return IntPtr.Size == 8
            ? SetWindowLongPtr64(hWnd, nIndex, newLong)
            : new IntPtr(SetWindowLong32(hWnd, nIndex, newLong.ToInt32()));
    }

    private void ApplySuggestedWindowRect(IntPtr lParam)
    {
        if (!CanUseWindowResources || lParam == IntPtr.Zero)
        {
            return;
        }

        var suggested = Marshal.PtrToStructure<RECT>(lParam);
        var width = Math.Max(1, suggested.Right - suggested.Left);
        var height = Math.Max(1, suggested.Bottom - suggested.Top);
        SetWindowPos(
            _hWnd,
            IntPtr.Zero,
            suggested.Left,
            suggested.Top,
            width,
            height,
            SWP_NOZORDER | SWP_NOACTIVATE);
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct RECT
    {
        public int Left;
        public int Top;
        public int Right;
        public int Bottom;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Auto)]
    private struct MONITORINFO
    {
        public int cbSize;
        public RECT rcMonitor;
        public RECT rcWork;
        public uint dwFlags;
    }
}

public enum ShellMode
{
    Login,
    Main,
}

file static class DispatcherQueueExtensions
{
    public static Task EnqueueAsync(this DispatcherQueue queue, Action action)
    {
        var tcs = new TaskCompletionSource<bool>();
        if (!queue.TryEnqueue(() =>
            {
                try
                {
                    action();
                    tcs.SetResult(true);
                }
                catch (Exception ex)
                {
                    tcs.SetException(ex);
                }
            }))
        {
            tcs.SetException(new InvalidOperationException("Failed to enqueue action."));
        }
        return tcs.Task;
    }
}
