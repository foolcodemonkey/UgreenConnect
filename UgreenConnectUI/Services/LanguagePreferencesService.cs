using System.Globalization;
using System.Text.Json;
using Microsoft.Windows.Globalization;

namespace UgreenConnect.Services;

public sealed class LanguagePreferencesService
{
    public const string ChineseLanguageTag = "zh-CN";
    public const string EnglishLanguageTag = "en-US";

    private const string FileName = "language-settings.json";

    public string CurrentLanguage { get; private set; } = ChineseLanguageTag;

    public void Initialize()
    {
        CurrentLanguage = NormalizeLanguage(LoadStoredLanguage());
        ApplyLanguage(CurrentLanguage);
    }

    public bool IsChinese()
    {
        return string.Equals(CurrentLanguage, ChineseLanguageTag, StringComparison.OrdinalIgnoreCase);
    }

    public bool SetLanguage(string languageTag)
    {
        var normalized = NormalizeLanguage(languageTag);
        if (string.Equals(CurrentLanguage, normalized, StringComparison.OrdinalIgnoreCase))
        {
            return false;
        }

        CurrentLanguage = normalized;
        SaveStoredLanguage(normalized);
        ApplyLanguage(normalized);
        return true;
    }

    private static void ApplyLanguage(string languageTag)
    {
        var culture = new CultureInfo(languageTag);
        CultureInfo.DefaultThreadCurrentCulture = culture;
        CultureInfo.DefaultThreadCurrentUICulture = culture;
        CultureInfo.CurrentCulture = culture;
        CultureInfo.CurrentUICulture = culture;
        ApplicationLanguages.PrimaryLanguageOverride = languageTag;
    }

    private static string NormalizeLanguage(string? languageTag)
    {
        return string.Equals(languageTag, EnglishLanguageTag, StringComparison.OrdinalIgnoreCase)
            ? EnglishLanguageTag
            : ChineseLanguageTag;
    }

    private static string? LoadStoredLanguage()
    {
        try
        {
            var path = GetStoreFilePath();
            if (!File.Exists(path))
            {
                return null;
            }

            var json = File.ReadAllText(path);
            return JsonSerializer.Deserialize<LanguageSettings>(json)?.Language;
        }
        catch
        {
            return null;
        }
    }

    private static void SaveStoredLanguage(string languageTag)
    {
        var path = GetStoreFilePath();
        Directory.CreateDirectory(Path.GetDirectoryName(path)!);
        var json = JsonSerializer.Serialize(new LanguageSettings { Language = languageTag });
        File.WriteAllText(path, json);
    }

    private static string GetStoreFilePath()
    {
        var baseDir = Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "UgreenConnect");
        return Path.Combine(baseDir, FileName);
    }

    private sealed class LanguageSettings
    {
        public string Language { get; set; } = ChineseLanguageTag;
    }
}
