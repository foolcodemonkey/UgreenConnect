using Microsoft.Windows.ApplicationModel.Resources;

namespace UgreenConnect.Infrastructure;

public static class LocalizedStrings
{
    public static string Get(string key)
    {
        if (string.IsNullOrWhiteSpace(key))
        {
            return string.Empty;
        }

        var loader = new ResourceLoader();
        foreach (var candidate in GetLookupCandidates(key))
        {
            try
            {
                var value = loader.GetString(candidate);
                if (!string.IsNullOrWhiteSpace(value))
                {
                    return value;
                }
            }
            catch
            {
                // Some WinUI 3 desktop builds throw for dotted resource identifiers.
            }
        }

        return key;
    }

    public static string Format(string key, params object[] args)
    {
        var template = Get(key);
        return args == null || args.Length == 0 ? template : string.Format(template, args);
    }

    private static IEnumerable<string> GetLookupCandidates(string key)
    {
        if (!key.Contains('.'))
        {
            yield return key;
            yield break;
        }

        yield return key.Replace('.', '_');
        yield return key;
    }
}
