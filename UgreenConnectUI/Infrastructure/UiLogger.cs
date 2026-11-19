using System;
using System.IO;
using System.Text;
using System.Text.Json;

namespace UgreenConnect.Infrastructure;

public static class UiLogger
{
    private const string EnvLogDir = "UGREENCONNECT_LOG_DIR";
    private const string EnvJson = "UGREENCONNECT_LOG_JSON";
    private const int MaxSizeBytes = 20 * 1024 * 1024;
    private const int MaxBackups = 10;
    private const int MaxAgeDays = 7;
    private static readonly UTF8Encoding Utf8NoBom = new(false);
    private static readonly object Sync = new();
    private static readonly string LogDirectoryPath = ResolveLogDirectoryPath();
    private static readonly string LogFilePath = Path.Combine(LogDirectoryPath, "ui.log");
    private static readonly UiLogLevel MinimumLevel = ResolveMinimumLevel();
    private static readonly bool JsonEnabled = IsTruthyEnv(Environment.GetEnvironmentVariable(EnvJson));

    public static string CurrentLogFilePath => LogFilePath;

    public static void Debug(string message) => Write(UiLogLevel.Debug, "DEBUG", message, null);

    public static void Info(string message) => Write(UiLogLevel.Info, "INFO", message, null);

    public static void Warn(string message, Exception? ex = null) => Write(UiLogLevel.Warn, "WARN", message, ex);

    public static void Error(string message, Exception? ex = null) => Write(UiLogLevel.Error, "ERROR", message, ex);

    private static void Write(UiLogLevel level, string levelText, string message, Exception? ex)
    {
        if (level < MinimumLevel)
        {
            return;
        }

        try
        {
            lock (Sync)
            {
                Directory.CreateDirectory(LogDirectoryPath);
                var line = BuildLogLine(levelText, message, ex) + Environment.NewLine;
                RotateIfNeeded(Utf8NoBom.GetByteCount(line));
                File.AppendAllText(LogFilePath, line, Utf8NoBom);
            }
        }
        catch
        {
            // never crash UI for logging failures
        }
    }

    private static string BuildLogLine(string levelText, string message, Exception? ex)
    {
        if (JsonEnabled)
        {
            return JsonSerializer.Serialize(new
            {
                ts = DateTimeOffset.Now,
                level = levelText,
                role = "ui",
                msg = message ?? string.Empty,
                ex = ex == null ? null : new
                {
                    type = ex.GetType().FullName,
                    message = ex.Message,
                    stackTrace = ex.StackTrace
                }
            });
        }

        var sb = new StringBuilder();
        sb.Append('[').Append(DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss.fff")).Append("] ");
        sb.Append('[').Append(levelText).Append("] ");
        sb.Append(message ?? string.Empty);
        if (ex != null)
        {
            sb.Append(" | ex=").Append(ex.GetType().FullName).Append(": ").Append(ex.Message);
            sb.AppendLine();
            sb.Append(ex.StackTrace);
        }

        return sb.ToString();
    }

    private static string ResolveLogDirectoryPath()
    {
        try
        {
            var configured = Environment.GetEnvironmentVariable(EnvLogDir);
            if (!string.IsNullOrWhiteSpace(configured))
            {
                var configuredPath = Path.GetFullPath(configured);
                return EnsureWritableDirectory(configuredPath);
            }

            var baseDir = Path.GetFullPath(Path.Combine(AppContext.BaseDirectory, "logs"));
            return EnsureWritableDirectory(baseDir);
        }
        catch
        {
            var fallback = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "UgreenConnect", "logs");
            return EnsureWritableDirectory(fallback);
        }
    }

    private static string EnsureWritableDirectory(string path)
    {
        Directory.CreateDirectory(path);
        var probe = Path.Combine(path, $".write-test-{Guid.NewGuid():N}.tmp");
        File.WriteAllText(probe, string.Empty, Utf8NoBom);
        File.Delete(probe);
        return path;
    }

    private static UiLogLevel ResolveMinimumLevel()
    {
        return UnifiedLoggingConfig.DebugEnabled
            ? UiLogLevel.Debug
            : UiLogLevel.Info;
    }

    private static bool IsTruthyEnv(string? value)
    {
        if (string.IsNullOrWhiteSpace(value))
        {
            return false;
        }

        return value.Trim().ToLowerInvariant() switch
        {
            "1" => true,
            "true" => true,
            "yes" => true,
            "on" => true,
            _ => false
        };
    }

    private static void RotateIfNeeded(int incomingBytes)
    {
        var info = new FileInfo(LogFilePath);
        if (!info.Exists || info.Length + incomingBytes <= MaxSizeBytes)
        {
            CleanupArchives();
            return;
        }

        var archivedPath = $"{LogFilePath}.{DateTime.Now:yyyyMMdd-HHmmss.fffffff}";
        File.Move(LogFilePath, archivedPath, overwrite: false);
        CleanupArchives();
    }

    private static void CleanupArchives()
    {
        var dir = new DirectoryInfo(LogDirectoryPath);
        if (!dir.Exists)
        {
            return;
        }

        var archives = dir.GetFiles("ui.log.*");
        var minWriteTime = DateTime.Now.AddDays(-MaxAgeDays);
        foreach (var archive in archives)
        {
            if (archive.LastWriteTime < minWriteTime)
            {
                TryDelete(archive);
            }
        }

        archives = dir.GetFiles("ui.log.*");
        Array.Sort(archives, static (left, right) => right.LastWriteTimeUtc.CompareTo(left.LastWriteTimeUtc));
        for (var i = MaxBackups; i < archives.Length; i++)
        {
            TryDelete(archives[i]);
        }
    }

    private static void TryDelete(FileInfo file)
    {
        try
        {
            file.Delete();
        }
        catch
        {
            // keep best-effort cleanup only
        }
    }

    private enum UiLogLevel
    {
        Debug,
        Info,
        Warn,
        Error
    }
}
