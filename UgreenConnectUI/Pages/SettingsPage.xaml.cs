using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;
using UgreenConnect.Infrastructure;
using UgreenConnect.Services;

namespace UgreenConnect.Pages;

public sealed partial class SettingsPage : Page
{
    private bool _languageInitializing;
    private bool _stateSubscribed;

    public SettingsPage()
    {
        InitializeComponent();
        LanguageSwitch.Toggled += LanguageSwitch_Toggled;
        Loaded += SettingsPage_Loaded;
        Unloaded += SettingsPage_Unloaded;
    }

    private void SettingsPage_Loaded(object sender, RoutedEventArgs e)
    {
        EnsureStateSubscribed();
        UpdateAccountName();

        _languageInitializing = true;
        LanguageSwitch.IsOn = App.CurrentApp.LanguagePreferences.IsChinese();
        _languageInitializing = false;

        VersionBlock.Text = LocalizedStrings.Get("Settings.Version.Loading");
        RefreshVersion();

        SecretSourceBlock.Text = LocalizedStrings.Format("MainWindow.Status.SecretSource", App.CurrentApp.SecretStore.GetSecretSource());
    }

    private void SettingsPage_Unloaded(object sender, RoutedEventArgs e)
    {
        if (!_stateSubscribed)
        {
            return;
        }

        App.CurrentApp.State.PropertyChanged -= AppState_PropertyChanged;
        _stateSubscribed = false;
    }

    private void AppState_PropertyChanged(object? sender, System.ComponentModel.PropertyChangedEventArgs e)
    {
        if (e.PropertyName != nameof(AppState.Account))
        {
            return;
        }

        DispatcherQueue.TryEnqueue(UpdateAccountName);
    }

    private void EnsureStateSubscribed()
    {
        if (_stateSubscribed)
        {
            return;
        }

        App.CurrentApp.State.PropertyChanged += AppState_PropertyChanged;
        _stateSubscribed = true;
    }

    private void UpdateAccountName()
    {
        AccountNameBlock.Text = AccountDisplay.GetDisplayName(App.CurrentApp.State.Account);
    }

    private void LanguageSwitch_Toggled(object sender, RoutedEventArgs e)
    {
        if (_languageInitializing)
        {
            return;
        }

        var nextLanguage = LanguageSwitch.IsOn
            ? LanguagePreferencesService.ChineseLanguageTag
            : LanguagePreferencesService.EnglishLanguageTag;

        if (!App.CurrentApp.LanguagePreferences.SetLanguage(nextLanguage))
        {
            return;
        }

        App.CurrentApp.RecreateMainWindow("settings");
    }

    private void SaveSecret_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            var secret = HostSecretBox.Password.Trim();
            if (string.IsNullOrWhiteSpace(secret))
            {
                StatusBlock.Text = LocalizedStrings.Get("Settings.Error.SecretEmpty");
                return;
            }
            App.CurrentApp.SecretStore.SaveHostApiSecret(secret);
            App.CurrentApp.HostApi.SetHostSecret(secret);
            SecretSourceBlock.Text = LocalizedStrings.Format("MainWindow.Status.SecretSource", App.CurrentApp.SecretStore.GetSecretSource());
            StatusBlock.Text = LocalizedStrings.Get("Settings.Status.SecretSaved");
        }
        catch (Exception ex)
        {
            StatusBlock.Text = ex.Message;
        }
    }

    private void ResetSecret_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            App.CurrentApp.SecretStore.ResetLocalSecret();
            HostSecretBox.Password = string.Empty;
            SecretSourceBlock.Text = LocalizedStrings.Format("MainWindow.Status.SecretSource", App.CurrentApp.SecretStore.GetSecretSource());
            StatusBlock.Text = LocalizedStrings.Get("Settings.Status.SecretReset");
        }
        catch (Exception ex)
        {
            StatusBlock.Text = ex.Message;
        }
    }

    private async void TestConnectivity_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            var status = await App.CurrentApp.HostApi.GetHostStatusAsync();
            StatusBlock.Text = status == null
                ? LocalizedStrings.Get("MainWindow.Status.HostUnreachable")
                : LocalizedStrings.Format("MainWindow.Status.HostReachable", status.State);
        }
        catch (Exception ex)
        {
            StatusBlock.Text = LocalizedStrings.Format("MainWindow.Status.HostReachableFailed", ex.Message);
        }
    }

    private void RefreshVersion_Click(object sender, RoutedEventArgs e)
    {
        RefreshVersion();
    }

    private void RefreshVersion()
    {
        try
        {
            VersionBlock.Text = LocalizedStrings.Get("Settings.Version.Loading");
            VersionBlock.Text = App.CurrentApp.InstallMetadata.ReadInstallVersion();
        }
        catch (Exception ex)
        {
            VersionBlock.Text = LocalizedStrings.Format("Settings.Version.RegistryFailed", ex.Message);
        }
    }

    private async void RestartHost_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            await App.CurrentApp.HostApi.PostHostActionAsync("restart");
            StatusBlock.Text = LocalizedStrings.Get("Settings.Status.RestartRequested");
        }
        catch (Exception ex)
        {
            StatusBlock.Text = ex.Message;
        }
    }

    private async void Logout_Click(object sender, RoutedEventArgs e)
    {
        var mw = App.CurrentApp.GetMainWindow();
        if (mw == null)
        {
            StatusBlock.Text = LocalizedStrings.Get("Settings.Status.MainWindowMissing");
            return;
        }

        var ok = await mw.ConfirmAndLogoutAsync();
        StatusBlock.Text = ok
            ? LocalizedStrings.Get("Settings.Status.LogoutResult.Success")
            : LocalizedStrings.Get("Settings.Status.LogoutResult.Failed");
    }

    private void AgreementButton_Click(object sender, RoutedEventArgs e)
    {
        Frame?.Navigate(typeof(SettingsDetailPage), "agreement");
    }

    private void PrivacyButton_Click(object sender, RoutedEventArgs e)
    {
        Frame?.Navigate(typeof(SettingsDetailPage), "privacy");
    }

    private void AboutButton_Click(object sender, RoutedEventArgs e)
    {
        Frame?.Navigate(typeof(SettingsDetailPage), "about");
    }
}
