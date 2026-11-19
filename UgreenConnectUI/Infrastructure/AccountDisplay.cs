using UgreenConnect.Models;

namespace UgreenConnect.Infrastructure;

public static class AccountDisplay
{
    public static string GetDisplayName(AccountInfo? account)
    {
        if (!string.IsNullOrWhiteSpace(account?.AccountName))
        {
            return account.AccountName.Trim();
        }

        if (account?.AccountId > 0)
        {
            return account.AccountId.ToString();
        }

        return LocalizedStrings.Get("MainWindow.UserNameTextBlock.Text");
    }
}
