using System.Diagnostics;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;
using UgreenConnect.Infrastructure;
using UgreenConnect.Models;
using UgreenConnect.Services;
using Windows.UI;

namespace UgreenConnect.Pages;

public sealed partial class LoginPage : Page
{
    private static readonly SolidColorBrush MessageInfoBrush = new(Color.FromArgb(0xFF, 0xDC, 0xEA, 0xF6));
    private static readonly SolidColorBrush MessageErrorBrush = new(Color.FromArgb(0xFF, 0xFF, 0xB4, 0xAB));

    public LoginPage()
    {
        try
        {
            UiLogger.Info("LoginPage: Constructor start");
            InitializeComponent();
            UiLogger.Info("LoginPage: InitializeComponent completed");
            App.CurrentApp.State.PropertyChanged += State_PropertyChanged;
            Loaded += LoginPage_Loaded;
            Unloaded += LoginPage_Unloaded;
        }
        catch (Exception ex)
        {
            UiLogger.Error("LoginPage: Constructor failed", ex);
            throw;
        }
    }

    private void LoginPage_Loaded(object sender, RoutedEventArgs e)
    {
        PrepareForLoginDisplay();
    }

    private void LoginPage_Unloaded(object sender, RoutedEventArgs e)
    {
        App.CurrentApp.State.PropertyChanged -= State_PropertyChanged;
        Loaded -= LoginPage_Loaded;
        Unloaded -= LoginPage_Unloaded;
    }

    private void State_PropertyChanged(object? sender, System.ComponentModel.PropertyChangedEventArgs e)
    {
        if (e.PropertyName != nameof(AppState.ServiceStatusMessage) &&
            e.PropertyName != nameof(AppState.IsHostStarting) &&
            e.PropertyName != nameof(AppState.HostReady) &&
            e.PropertyName != nameof(AppState.LastError) &&
            e.PropertyName != nameof(AppState.LoginNotice))
        {
            return;
        }
        if (!DispatcherQueue.TryEnqueue(RefreshServiceStartupMessage))
        {
            RefreshServiceStartupMessage();
        }
    }

    private void RefreshServiceStartupMessage()
    {
        var state = App.CurrentApp.State;
        if (!string.IsNullOrWhiteSpace(state.LoginNotice))
        {
            SetBusy(false);
            SetMessage(state.LoginNotice);
            return;
        }

        if (state.IsHostStarting)
        {
            SetBusy(true);
            SetMessage(state.ServiceStatusMessage);
            return;
        }

        SetBusy(false);
        if (state.HostReady)
        {
            SetMessage(string.Empty);
            return;
        }

        if (!string.IsNullOrWhiteSpace(state.LastError))
        {
            SetMessage(state.LastError, isError: true);
            return;
        }

        SetMessage(state.ServiceStatusMessage);
    }

    public void PrepareForLoginDisplay()
    {
        SetBusy(false);
        SetMessage(string.Empty);
        RefreshServiceStartupMessage();
        LoadSavedCredentials();
    }

    private async void Login_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            if (!App.CurrentApp.State.HostApiReady)
            {
                SetMessage(LocalizedStrings.Get("Login.Error.HostNotReady"), isError: true);
                return;
            }
            SetBusy(true);
            App.CurrentApp.State.LoginNotice = string.Empty;
            SetMessage(string.Empty);
            var username = UsernameBox.Text.Trim();
            var password = PasswordBox.Password.Trim();
            if (string.IsNullOrWhiteSpace(username) || string.IsNullOrWhiteSpace(password))
            {
                SetMessage(LocalizedStrings.Get("Login.Error.EmptyCredentials"), isError: true);
                return;
            }

            var loginContext = await App.CurrentApp.LoginContext.PrepareAsync();
            Debug.WriteLine($"[LoginPage] context app={loginContext.App}, platform={loginContext.Platform}, accountType={loginContext.AccountType}, version={loginContext.Version}, terminalCode={loginContext.TerminalCode}");

            var req = new LoginRequest
            {
                App = loginContext.App,
                Enterprise = null,
                AccountType = loginContext.AccountType,
                Username = username,
                Password = App.CurrentApp.PasswordCrypto.EncryptOrPlain(password),
                Platform = loginContext.Platform,
                TerminalCode = loginContext.TerminalCode,
                Version = loginContext.Version,
            };

            var result = await App.CurrentApp.Auth.LoginAsync(req);
            Debug.WriteLine($"[LoginPage] login result success={result.Success}, message={result.Message}");
            if (!result.Success)
            {
                SetMessage(result.Message, isError: true);
                return;
            }

            SetMessage(LocalizedStrings.Get("Login.Success"));
            SaveOrClearCredentials();
            var mw = App.CurrentApp.GetMainWindow();
            mw?.NavigateTo("connection");
        }
        catch (Exception ex)
        {
            Debug.WriteLine($"[LoginPage] login exception: {ex}");
            SetMessage(ex.Message, isError: true);
        }
        finally
        {
            SetBusy(false);
        }
    }

    private void SetMessage(string? message, bool isError = false)
    {
        MessageBlock.Foreground = isError ? MessageErrorBrush : MessageInfoBrush;
        MessageBlock.Text = message ?? string.Empty;
    }

    private void SetBusy(bool isBusy)
    {
        BusyRing.IsActive = isBusy;
        BusyRing.Visibility = isBusy ? Visibility.Visible : Visibility.Collapsed;
    }

    private void LoadSavedCredentials()
    {
        try
        {
            var saved = App.CurrentApp.SavedLoginStore.Load();
            if (saved is null)
            {
                return;
            }

            if (!string.IsNullOrEmpty(saved.Username))
            {
                UsernameBox.Text = saved.Username;
            }

            if (saved.RememberPassword && !string.IsNullOrEmpty(saved.Password))
            {
                PasswordBox.Password = saved.Password;
                RememberPasswordCheckBox.IsChecked = true;
            }
            else
            {
                RememberPasswordCheckBox.IsChecked = false;
            }
        }
        catch (Exception ex)
        {
            UiLogger.Warn("LoginPage: load saved credentials failed", ex);
        }
    }

    private void SaveOrClearCredentials()
    {
        try
        {
            var remember = RememberPasswordCheckBox.IsChecked == true;
            if (remember)
            {
                App.CurrentApp.SavedLoginStore.Save(new SavedLogin
                {
                    Username = UsernameBox.Text.Trim(),
                    Password = PasswordBox.Password,
                    RememberPassword = true,
                });
            }
            else
            {
                App.CurrentApp.SavedLoginStore.Clear();
            }
        }
        catch (Exception ex)
        {
            UiLogger.Warn("LoginPage: save credentials failed", ex);
        }
    }
}
