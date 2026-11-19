using System.Text.Json;

namespace UgreenConnect.Infrastructure;

internal static class UnifiedLoggingConfig
{
    private const string ConfigFileName = "ugreenconnect-logging.json";

    public static bool DebugEnabled => Load().DebugEnabled;

    private static LoggingConfig Load()
    {
        var path = GetConfigPath();
        var defaults = new LoggingConfig { DebugEnabled = true };
        try
        {
            var directory = Path.GetDirectoryName(path);
            if (!string.IsNullOrWhiteSpace(directory))
            {
                Directory.CreateDirectory(directory);
            }

            if (File.Exists(path))
            {
                var raw = File.ReadAllText(path);
                var parsed = JsonSerializer.Deserialize<LoggingConfig>(raw);
                if (parsed != null)
                {
                    return parsed;
                }
            }

            var payload = JsonSerializer.Serialize(defaults, new JsonSerializerOptions
            {
                WriteIndented = true
            });
            File.WriteAllText(path, payload);
        }
        catch
        {
            return defaults;
        }

        return defaults;
    }

    private static string GetConfigPath()
    {
        var configDir = Path.GetFullPath(Path.Combine(AppContext.BaseDirectory, "config"));
        return Path.Combine(configDir, ConfigFileName);
    }

    private sealed class LoggingConfig
    {
        public bool DebugEnabled { get; set; }
    }
}
