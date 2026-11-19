using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using UgreenConnect.Infrastructure;
using UgreenConnect.Models;

namespace UgreenConnect.Pages;

public sealed partial class PasswordPage : Page
{
    public PasswordPage()
    {
        InitializeComponent();
    }

    private async void Submit_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            BusyRing.IsActive = true;
            BusyRing.Visibility = Visibility.Visible;
            SubmitButton.IsEnabled = false;
            MessageBlock.Text = string.Empty;

            var oldPwd = OldPasswordBox.Password.Trim();
            var newPwd = NewPasswordBox.Password.Trim();
            var confirm = ConfirmPasswordBox.Password.Trim();
            if (string.IsNullOrWhiteSpace(oldPwd) ||
                string.IsNullOrWhiteSpace(newPwd) ||
                string.IsNullOrWhiteSpace(confirm))
            {
                MessageBlock.Text = LocalizedStrings.Get("Password.Error.IncompleteFields");
                return;
            }
            if (!string.Equals(newPwd, confirm, StringComparison.Ordinal))
            {
                MessageBlock.Text = LocalizedStrings.Get("Password.Error.NewPasswordMismatch");
                return;
            }

            var crypto = App.CurrentApp.PasswordCrypto;
            var response = await App.CurrentApp.HostApi.ChangePasswordAsync(new PasswordChangeRequest
            {
                OldPassword = crypto.EncryptOrPlain(oldPwd),
                NewPassword = crypto.EncryptOrPlain(newPwd),
                ConfirmPassword = crypto.EncryptOrPlain(confirm),
            });

            if (response?.Code == 0)
            {
                ClearPasswordFields();
                var notice = LocalizedStrings.Get("Password.ChangeSucceededLoginRequired");
                var mainWindow = App.CurrentApp.GetMainWindow();
                if (mainWindow is null)
                {
                    UiLogger.Warn("PasswordPage: password changed but MainWindow is unavailable for logout navigation");
                    App.CurrentApp.State.LoginNotice = notice;
                    App.CurrentApp.State.IsLoggedIn = false;
                    App.CurrentApp.State.Account = null;
                    App.CurrentApp.State.LastError = string.Empty;
                    MessageBlock.Text = notice;
                    return;
                }

                await mainWindow.LogoutAndNavigateToLoginAsync(
                    requireConfirmation: false,
                    loginNotice: notice,
                    forceLocalLogout: true,
                    showCleanupWarning: false);
                return;
            }

            MessageBlock.Text = response?.Message ?? LocalizedStrings.Get("Password.Error.ChangeFailed");
        }
        catch (Exception ex)
        {
            MessageBlock.Text = ex.Message;
        }
        finally
        {
            BusyRing.IsActive = false;
            BusyRing.Visibility = Visibility.Collapsed;
            SubmitButton.IsEnabled = true;
        }
    }

    private void ClearPasswordFields()
    {
        OldPasswordBox.Password = string.Empty;
        NewPasswordBox.Password = string.Empty;
        ConfirmPasswordBox.Password = string.Empty;
    }
}
