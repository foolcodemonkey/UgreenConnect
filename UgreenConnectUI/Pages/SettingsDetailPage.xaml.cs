using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Navigation;
using UgreenConnect.Infrastructure;

namespace UgreenConnect.Pages;

public sealed partial class SettingsDetailPage : Page
{
    public SettingsDetailPage()
    {
        InitializeComponent();
    }

    protected override void OnNavigatedTo(NavigationEventArgs e)
    {
        base.OnNavigatedTo(e);

        var section = (e.Parameter as string)?.Trim().ToLowerInvariant();
        TitleBlock.Text = LocalizedStrings.Get(BuildTitleKey(section));
        ContentBlock.Text = LocalizedStrings.Get(BuildBodyKey(section));
    }

    private void Back_Click(object sender, RoutedEventArgs e)
    {
        if (Frame?.CanGoBack == true)
        {
            Frame.GoBack();
        }
    }

    private static string BuildTitleKey(string? section)
    {
        return section switch
        {
            "agreement" => "SettingsDetail.Agreement.Title",
            "privacy" => "SettingsDetail.Privacy.Title",
            "about" => "SettingsDetail.About.Title",
            _ => "SettingsDetail.DefaultTitle"
        };
    }

    private static string BuildBodyKey(string? section)
    {
        return section switch
        {
            "agreement" => "SettingsDetail.Agreement.Body",
            "privacy" => "SettingsDetail.Privacy.Body",
            "about" => "SettingsDetail.About.Body",
            _ => "SettingsDetail.DefaultBody"
        };
    }
}
