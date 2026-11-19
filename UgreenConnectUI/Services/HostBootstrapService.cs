using System.Diagnostics;
using System.Globalization;
using System.Linq;
using System.Net;
using System.Text.Json;
using UgreenConnect.Infrastructure;

namespace UgreenConnect.Services;

public sealed class HostBootstrapService
{
    private static readonly TimeSpan HostAliveWaitTimeout = TimeSpan.FromSeconds(5);
    private static readonly TimeSpan HostAlivePollInterval = TimeSpan.FromMilliseconds(250);
    private const string DefaultServiceName = "UgreenConnectHost";
    private readonly string _hostApiBaseUrl;
    private readonly string _hostApiSecret;

    public HostBootstrapService(string hostApiBaseUrl, string hostApiSecret)
    {
        _hostApiBaseUrl = hostApiBaseUrl.TrimEnd('/');
        _hostApiSecret = hostApiSecret ?? string.Empty;
    }

    public async Task<bool> EnsureHostRunningAsync(CancellationToken ct = default)
    {
        var paths = ResolveHostBootstrapPaths();
        if (await IsHostHealthyAsync(ct))
        {
            var liveHost = TryFindExistingHostProcess(paths);
            UiLogger.Info(
                $"Host API already healthy before launch: pid={liveHost.ProcessId?.ToString(CultureInfo.InvariantCulture) ?? "-"} " +
                $"source={liveHost.Source}");
            return true;
        }

        var serviceOutcome = await EnsureWindowsServiceRunningAsync(paths, ct);
        if (serviceOutcome is HostServiceEnsureResult.Running or HostServiceEnsureResult.Started)
        {
            using var serviceWaitCts = CancellationTokenSource.CreateLinkedTokenSource(ct);
            serviceWaitCts.CancelAfter(HostAliveWaitTimeout);
            var aliveWait = Stopwatch.StartNew();
            try
            {
                while (true)
                {
                    if (await IsHostHealthyAsync(serviceWaitCts.Token))
                    {
                        aliveWait.Stop();
                        UiLogger.Info(
                            $"Host health observed via service: state={serviceOutcome} waitMs={aliveWait.ElapsedMilliseconds}");
                        return true;
                    }

                    await Task.Delay(HostAlivePollInterval, serviceWaitCts.Token);
                }
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                throw;
            }
            catch (OperationCanceledException)
            {
                aliveWait.Stop();
                UiLogger.Warn(
                    $"Host service {serviceOutcome} but health not observed within {HostAliveWaitTimeout.TotalMilliseconds}ms");
            }
        }

        if (!CanUseDetachedFallback(paths))
        {
            UiLogger.Warn(
                $"Host service ensure did not reach healthy state and detached fallback is disabled: state={serviceOutcome}");
            return false;
        }

        var existingHost = TryFindExistingHostProcess(paths);
        if (existingHost.IsRunning)
        {
            if (await IsHostHealthyAsync(ct))
            {
                UiLogger.Info(
                    $"Host process already running: pid={existingHost.ProcessId?.ToString(CultureInfo.InvariantCulture) ?? "-"} " +
                    $"source={existingHost.Source}");
                return true;
            }

            UiLogger.Warn(
                $"Host process is running but API is unhealthy, cleaning stale instance: " +
                $"pid={existingHost.ProcessId?.ToString(CultureInfo.InvariantCulture) ?? "-"} source={existingHost.Source}");
            CleanupStaleHost(paths, existingHost.ProcessId, "unhealthy-existing-host");
        }

        var launch = StartHostDetached(paths);
        UiLogger.Info(
            $"Host process launch requested: pid={(launch.ProcessId?.ToString(CultureInfo.InvariantCulture) ?? "-")} " +
            $"launchMs={launch.StartElapsedMs} exe={launch.HostExePath}");

        using var waitCts = CancellationTokenSource.CreateLinkedTokenSource(ct);
        waitCts.CancelAfter(HostAliveWaitTimeout);
        var processAliveWait = Stopwatch.StartNew();
        try
        {
            while (true)
            {
                if (await IsHostHealthyAsync(waitCts.Token))
                {
                    processAliveWait.Stop();
                    UiLogger.Info(
                        $"Host health observed after launch: pid={(launch.ProcessId?.ToString(CultureInfo.InvariantCulture) ?? "-")} " +
                        $"waitMs={processAliveWait.ElapsedMilliseconds} totalMs={launch.StartElapsedMs + processAliveWait.ElapsedMilliseconds}");
                    return true;
                }

                await Task.Delay(HostAlivePollInterval, waitCts.Token);
            }
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (OperationCanceledException)
        {
            // Timed out waiting for alive; the process launch itself may still succeed shortly after.
        }

        processAliveWait.Stop();
        if (await IsHostHealthyAsync(ct))
        {
            var liveHost = TryFindExistingHostProcess(paths);
            UiLogger.Info(
                $"Host health observed after timeout window: pid={liveHost.ProcessId?.ToString(CultureInfo.InvariantCulture) ?? "-"} " +
                $"source={liveHost.Source} waitMs={processAliveWait.ElapsedMilliseconds}");
            return true;
        }

        UiLogger.Warn(
            $"Host health not observed within {HostAliveWaitTimeout.TotalMilliseconds}ms after launch; " +
            $"pid={(launch.ProcessId?.ToString(CultureInfo.InvariantCulture) ?? "-")} launchMs={launch.StartElapsedMs}");
        return false;
    }

    private enum HostServiceEnsureResult
    {
        Missing,
        Running,
        Started,
        Failed,
    }

    private async Task<HostServiceEnsureResult> EnsureWindowsServiceRunningAsync(HostBootstrapPaths paths, CancellationToken ct)
    {
        if (!OperatingSystem.IsWindows())
        {
            return HostServiceEnsureResult.Missing;
        }

        var query = await RunServiceControlAsync("query", ct);
        if (query.ExitCode != 0)
        {
            UiLogger.Warn($"Host service query unavailable, attempting service re-register: exit={query.ExitCode}");
            return await ReinstallAndStartWindowsServiceAsync(paths, ct)
                ? HostServiceEnsureResult.Started
                : HostServiceEnsureResult.Failed;
        }

        if (query.Output.Contains("RUNNING", StringComparison.OrdinalIgnoreCase))
        {
            UiLogger.Info("Host service already running.");
            return HostServiceEnsureResult.Running;
        }

        UiLogger.Info("Host service not running, requesting service start.");
        var start = await RunServiceControlAsync("start", ct);
        if (start.ExitCode != 0)
        {
            UiLogger.Warn($"Host service start failed: exit={start.ExitCode} output={start.Output}");
            return HostServiceEnsureResult.Failed;
        }

        return HostServiceEnsureResult.Started;
    }

    private async Task<bool> ReinstallAndStartWindowsServiceAsync(HostBootstrapPaths paths, CancellationToken ct)
    {
        if (string.IsNullOrWhiteSpace(paths.HostExePath) || !File.Exists(paths.HostExePath))
        {
            UiLogger.Warn("Host service reinstall skipped: host exe missing.");
            return false;
        }

        var hostApiListen = ResolveHostApiListenAddress();
        var configPath = Path.Combine(paths.HomeDir, "config", "config.yaml");
        var mqttGatewayConfig = Path.Combine(paths.HomeDir, "config", "mqtt-gateway.json");
        var environmentConfig = Path.Combine(paths.HomeDir, "config", "windows-environments.json");
        var installArgs = new List<string>
        {
            "-service", "install",
            "-service-name", DefaultServiceName,
            "-service-display-name", "UgreenConnect Host",
            "-service-description", "UgreenConnect host supervisor service",
            "-host-api", hostApiListen,
            "-home-dir", Quote(paths.HomeDir),
            "-runtime-dir", Quote(paths.RuntimeDir),
            "-log-dir", Quote(paths.LogDir),
            "-config", Quote(configPath),
            "-environment-config", Quote(environmentConfig),
            "-business-api-base-url", "http://app.v4.oceanbluecloud.com",
            "-ctrl-api-base-url", "http://ctrl.v4.oceanbluecloud.com",
            "-mqtt-gateway-base-url", "http://127.0.0.1:18092",
            "-mqtt-gateway-embedded",
            "-mqtt-gateway-config", Quote(mqttGatewayConfig),
        };

        if (!string.IsNullOrWhiteSpace(paths.CoreExePath) && File.Exists(paths.CoreExePath))
        {
            installArgs.Add("-core-bin");
            installArgs.Add(Quote(paths.CoreExePath));
        }

        if (!string.IsNullOrWhiteSpace(_hostApiSecret))
        {
            installArgs.Add("-host-api-secret");
            installArgs.Add(Quote(_hostApiSecret));
        }

        UiLogger.Warn($"Host service missing, reinstalling service: exe={paths.HostExePath}");

        var psi = new ProcessStartInfo
        {
            FileName = paths.HostExePath,
            Arguments = string.Join(' ', installArgs),
            WorkingDirectory = Path.GetDirectoryName(paths.HostExePath) ?? Environment.CurrentDirectory,
            UseShellExecute = false,
            CreateNoWindow = true,
            WindowStyle = ProcessWindowStyle.Hidden,
        };

        try
        {
            using var process = Process.Start(psi);
            if (process is null)
            {
                UiLogger.Warn("Host service reinstall failed: process start returned null.");
                return false;
            }

            await process.WaitForExitAsync(ct);
            if (process.ExitCode != 0)
            {
                UiLogger.Warn($"Host service reinstall failed: exit={process.ExitCode}");
                return false;
            }

            UiLogger.Info("Host service reinstall succeeded.");
            return true;
        }
        catch (Exception ex)
        {
            UiLogger.Warn("Host service reinstall failed with exception.", ex);
            return false;
        }
    }

    private static async Task<(int ExitCode, string Output)> RunServiceControlAsync(string verb, CancellationToken ct)
    {
        var psi = new ProcessStartInfo
        {
            FileName = "sc.exe",
            Arguments = $"{verb} {DefaultServiceName}",
            RedirectStandardOutput = true,
            RedirectStandardError = true,
            UseShellExecute = false,
            CreateNoWindow = true,
            WindowStyle = ProcessWindowStyle.Hidden,
        };

        using var process = Process.Start(psi);
        if (process is null)
        {
            return (-1, "failed to launch sc.exe");
        }

        await process.WaitForExitAsync(ct);
        var output = (await process.StandardOutput.ReadToEndAsync()) + (await process.StandardError.ReadToEndAsync());
        return (process.ExitCode, output.Trim());
    }

    public bool ForceCleanupKnownHost(string reason)
    {
        var paths = ResolveHostBootstrapPaths();
        var existingHost = TryFindExistingHostProcess(paths);
        var cleaned = false;

        if (existingHost.IsRunning)
        {
            UiLogger.Info(
                $"Force cleanup known host: pid={existingHost.ProcessId?.ToString(CultureInfo.InvariantCulture) ?? "-"} " +
                $"source={existingHost.Source} reason={reason}");
            CleanupStaleHost(paths, existingHost.ProcessId, reason);
            cleaned = true;
        }

        foreach (var process in FindHostProcesses(paths.HostExePath))
        {
            try
            {
                CleanupStaleHost(paths, process.Id, reason + "-scan");
                cleaned = true;
            }
            finally
            {
                process.Dispose();
            }
        }

        if (!cleaned)
        {
            CleanupHostArtifacts(paths);
        }

        return cleaned;
    }

    private async Task<bool> IsHostHealthyAsync(CancellationToken ct)
    {
        try
        {
            using var http = new HttpClient
            {
                Timeout = TimeSpan.FromSeconds(2),
            };
            using var req = new HttpRequestMessage(HttpMethod.Get, _hostApiBaseUrl + "/health");
            if (!string.IsNullOrWhiteSpace(_hostApiSecret))
            {
                req.Headers.Authorization = new System.Net.Http.Headers.AuthenticationHeaderValue("Bearer", _hostApiSecret);
            }
            using var resp = await http.SendAsync(req, ct);
            return resp.StatusCode == HttpStatusCode.OK || resp.StatusCode == HttpStatusCode.Unauthorized;
        }
        catch
        {
            return false;
        }
    }

    private HostLaunchResult StartHostDetached(HostBootstrapPaths paths)
    {
        var startStopwatch = Stopwatch.StartNew();
        var hostExe = paths.HostExePath;
        if (string.IsNullOrWhiteSpace(hostExe) || !File.Exists(hostExe))
        {
            throw new FileNotFoundException("UgreenConnectHost.exe not found for UI wakeup.");
        }

        var coreExe = paths.CoreExePath;
        var homeDir = paths.HomeDir;
        var configPath = Path.Combine(homeDir, "config", "config.yaml");
        var mqttGatewayConfig = Path.Combine(homeDir, "config", "mqtt-gateway.json");
        var environmentConfig = Path.Combine(homeDir, "config", "windows-environments.json");
        var hostApiListen = ResolveHostApiListenAddress();

        EnsureDetachedHomeSeeded(paths);
        Directory.CreateDirectory(homeDir);
        var logDir = paths.LogDir;
        Directory.CreateDirectory(logDir);

        UiLogger.Info(
            $"Resolved host bootstrap paths: hostExe={hostExe} coreExe={coreExe} homeDir={homeDir} logDir={logDir}");

        var args = new List<string>
        {
            "-host-api", hostApiListen,
            "-home-dir", Quote(homeDir),
            "-runtime-dir", Quote(paths.RuntimeDir),
            "-log-dir", Quote(logDir),
            "-config", Quote(configPath),
            "-parent-pid", Environment.ProcessId.ToString(),
            "-environment-config", Quote(environmentConfig),
            "-business-api-base-url", "http://app.v4.oceanbluecloud.com",
            "-ctrl-api-base-url", "http://ctrl.v4.oceanbluecloud.com",
            "-mqtt-gateway-base-url", "http://127.0.0.1:18092",
            "-mqtt-gateway-embedded",
            "-mqtt-gateway-config", Quote(mqttGatewayConfig),
            "-launch-requested-at-unix-ms", DateTimeOffset.UtcNow.ToUnixTimeMilliseconds().ToString(CultureInfo.InvariantCulture),
        };

        if (!string.IsNullOrWhiteSpace(coreExe) && File.Exists(coreExe))
        {
            args.Add("-core-bin");
            args.Add(Quote(coreExe));
        }
        if (!string.IsNullOrWhiteSpace(_hostApiSecret))
        {
            args.Add("-host-api-secret");
            args.Add(Quote(_hostApiSecret));
        }

        var psi = new ProcessStartInfo
        {
            FileName = hostExe,
            Arguments = string.Join(' ', args),
            WorkingDirectory = Path.GetDirectoryName(hostExe) ?? Environment.CurrentDirectory,
            UseShellExecute = false,
            CreateNoWindow = true,
            WindowStyle = ProcessWindowStyle.Hidden,
        };
        var process = Process.Start(psi);
        startStopwatch.Stop();
        return new HostLaunchResult(hostExe, process?.Id, startStopwatch.ElapsedMilliseconds);
    }

    private sealed record HostLaunchResult(string HostExePath, int? ProcessId, long StartElapsedMs);
    private sealed record ExistingHostProcess(bool IsRunning, int? ProcessId, string Source);
    private sealed record HostBootstrapPaths(string HostExePath, string CoreExePath, string HomeDir, string RuntimeDir, string LogDir);

    private static bool CanUseDetachedFallback(HostBootstrapPaths paths)
    {
        if (!OperatingSystem.IsWindows())
        {
            return true;
        }

        if (!string.IsNullOrWhiteSpace(Environment.GetEnvironmentVariable("MIHOMO_ALLOW_DETACHED_HOST_FALLBACK")))
        {
            return true;
        }

        var repoRoot = Path.GetFullPath(TryFindRepoRoot()).TrimEnd(Path.DirectorySeparatorChar);
        var hostExe = Path.GetFullPath(paths.HostExePath ?? string.Empty);
        return !string.IsNullOrWhiteSpace(repoRoot) &&
            !string.IsNullOrWhiteSpace(hostExe) &&
            hostExe.StartsWith(repoRoot + Path.DirectorySeparatorChar, StringComparison.OrdinalIgnoreCase);
    }

    private HostBootstrapPaths ResolveHostBootstrapPaths()
    {
        var repoRoot = TryFindRepoRoot();
        var outputRoot = TryResolveOutputRoot();
        var hostExe = ResolveHostExe(repoRoot, outputRoot);
        var coreExe = ResolveCoreExe(repoRoot, outputRoot, hostExe);
        var homeDir = ResolveHomeDir(repoRoot, outputRoot, hostExe);
        var runtimeDir = homeDir;
        var logDir = Path.Combine(Path.GetDirectoryName(homeDir) ?? homeDir, "logs");
        return new HostBootstrapPaths(hostExe, coreExe, homeDir, runtimeDir, logDir);
    }

    private ExistingHostProcess TryFindExistingHostProcess(HostBootstrapPaths paths)
    {
        var manifestPid = TryReadHostPidFromManifest(Path.Combine(paths.RuntimeDir, "host-runtime.json"));
        if (IsRunningProcess(manifestPid))
        {
            return new ExistingHostProcess(true, manifestPid, "manifest");
        }

        var lockPid = TryReadHostPidFromLock(Path.Combine(paths.RuntimeDir, "host.lock"));
        if (IsRunningProcess(lockPid))
        {
            return new ExistingHostProcess(true, lockPid, "lock");
        }

        foreach (var process in FindHostProcesses(paths.HostExePath))
        {
            try
            {
                return new ExistingHostProcess(true, process.Id, "process-scan");
            }
            finally
            {
                process.Dispose();
            }
        }

        return new ExistingHostProcess(false, null, string.Empty);
    }

    private static int? TryReadHostPidFromManifest(string manifestPath)
    {
        try
        {
            if (!File.Exists(manifestPath))
            {
                return null;
            }

            using var stream = File.OpenRead(manifestPath);
            using var doc = JsonDocument.Parse(stream);
            if (!doc.RootElement.TryGetProperty("hostPid", out var hostPid))
            {
                return null;
            }

            return hostPid.ValueKind == JsonValueKind.Number && hostPid.TryGetInt32(out var pid) && pid > 0
                ? pid
                : null;
        }
        catch
        {
            return null;
        }
    }

    private static int? TryReadHostPidFromLock(string lockPath)
    {
        try
        {
            if (!File.Exists(lockPath))
            {
                return null;
            }

            var firstLine = File.ReadLines(lockPath).FirstOrDefault();
            return int.TryParse(firstLine?.Trim(), out var pid) && pid > 0 ? pid : null;
        }
        catch
        {
            return null;
        }
    }

    private static bool IsRunningProcess(int? pid)
    {
        if (pid is null or <= 0)
        {
            return false;
        }

        try
        {
            using var process = Process.GetProcessById(pid.Value);
            return !process.HasExited;
        }
        catch
        {
            return false;
        }
    }

    private static void CleanupStaleHost(HostBootstrapPaths paths, int? pid, string reason)
    {
        TryTerminateProcess(pid, paths.HostExePath, reason);
        CleanupHostArtifacts(paths);
    }

    private static void CleanupHostArtifacts(HostBootstrapPaths paths)
    {
        TryDeleteFile(Path.Combine(paths.RuntimeDir, "host.lock"));
        TryDeleteFile(Path.Combine(paths.RuntimeDir, "host-runtime.json"));
    }

    private static void TryDeleteFile(string path)
    {
        try
        {
            if (File.Exists(path))
            {
                File.Delete(path);
            }
        }
        catch
        {
            // Best effort only.
        }
    }

    private static void TryTerminateProcess(int? pid, string expectedExePath, string reason)
    {
        if (pid is null or <= 0)
        {
            return;
        }

        try
        {
            using var process = Process.GetProcessById(pid.Value);
            if (process.HasExited || !MatchesExpectedHostProcess(process, expectedExePath))
            {
                return;
            }

            UiLogger.Warn($"Terminating stale host process pid={pid.Value} reason={reason}");
            process.Kill(true);
            process.WaitForExit(3000);
        }
        catch (Exception ex)
        {
            UiLogger.Warn($"Terminate stale host failed pid={pid?.ToString(CultureInfo.InvariantCulture) ?? "-"} reason={reason}", ex);
        }
    }

    private static bool MatchesExpectedHostProcess(Process process, string expectedExePath)
    {
        try
        {
            var actualPath = process.MainModule?.FileName;
            if (!string.IsNullOrWhiteSpace(actualPath) && !string.IsNullOrWhiteSpace(expectedExePath))
            {
                return string.Equals(
                    Path.GetFullPath(actualPath),
                    Path.GetFullPath(expectedExePath),
                    StringComparison.OrdinalIgnoreCase);
            }
        }
        catch
        {
            // Fall through to process name check.
        }

        return string.Equals(process.ProcessName, "UgreenConnectHost", StringComparison.OrdinalIgnoreCase);
    }

    private static IEnumerable<Process> FindHostProcesses(string expectedExePath)
    {
        foreach (var process in Process.GetProcessesByName("UgreenConnectHost"))
        {
            var matched = false;
            try
            {
                if (process.HasExited)
                {
                    continue;
                }
                matched = MatchesExpectedHostProcess(process, expectedExePath);
            }
            catch
            {
                process.Dispose();
                continue;
            }

            if (!matched)
            {
                process.Dispose();
                continue;
            }

            yield return process;
        }
    }

    private string ResolveHostApiListenAddress()
    {
        if (Uri.TryCreate(_hostApiBaseUrl, UriKind.Absolute, out var uri))
        {
            var host = uri.Host;
            if (string.IsNullOrWhiteSpace(host) || host == "0.0.0.0" || host == "::")
            {
                host = IPAddress.Loopback.ToString();
            }

            var port = uri.IsDefaultPort
                ? (uri.Scheme == Uri.UriSchemeHttps ? 443 : 80)
                : uri.Port;

            return FormatHostPort(host, port);
        }

        return "127.0.0.1:19090";
    }

    private static string FormatHostPort(string host, int port)
    {
        if (host.Contains(':') && !host.StartsWith("[", StringComparison.Ordinal))
        {
            return $"[{host}]:{port}";
        }

        return $"{host}:{port}";
    }

    private static string ResolveHostExe(string repoRoot, string outputRoot)
    {
        var envPath = Environment.GetEnvironmentVariable("MIHOMO_HOST_EXE");
        if (!string.IsNullOrWhiteSpace(envPath))
        {
            return envPath;
        }

        var candidates = new[]
        {
            Path.Combine(outputRoot, "bin", "UgreenConnectHost.exe"),
            Path.Combine(AppContext.BaseDirectory, "UgreenConnectHost.exe"),
            Path.Combine(repoRoot, "bin", "UgreenConnectHost.exe"),
            Path.Combine(repoRoot, "UgreenConnectHost.exe"),
        };
        return candidates.FirstOrDefault(File.Exists) ?? string.Empty;
    }

    private static string ResolveCoreExe(string repoRoot, string outputRoot, string hostExe)
    {
        var envPath = Environment.GetEnvironmentVariable("MIHOMO_CORE_EXE");
        if (!string.IsNullOrWhiteSpace(envPath))
        {
            return envPath;
        }

        var hostDir = Path.GetDirectoryName(hostExe) ?? string.Empty;
        var localCore = Path.Combine(hostDir, "UgreenConnectCore.exe");
        if (File.Exists(localCore))
        {
            return localCore;
        }

        var candidates = new[]
        {
            Path.Combine(outputRoot, "bin", "UgreenConnectCore.exe"),
            Path.Combine(repoRoot, "bin", "UgreenConnectCore.exe"),
            Path.Combine(repoRoot, "UgreenConnectCore.exe"),
        };
        return candidates.FirstOrDefault(File.Exists) ?? string.Empty;
    }

    private static string ResolveHomeDir(string repoRoot, string outputRoot, string hostExe)
    {
        var envPath = Environment.GetEnvironmentVariable("MIHOMO_HOME_DIR");
        if (!string.IsNullOrWhiteSpace(envPath))
        {
            return envPath;
        }

        var hostDir = Path.GetDirectoryName(hostExe) ?? AppContext.BaseDirectory;
        var localConfig = Path.Combine(hostDir, "config");
        if (Directory.Exists(localConfig))
        {
            if (ShouldUseWritableDetachedHome(hostDir))
            {
                return ResolveWritableDetachedHomeDir();
            }
            return localConfig;
        }

        var localApp = Path.Combine(hostDir, "app");
        if (Directory.Exists(localApp))
        {
            if (ShouldUseWritableDetachedHome(hostDir))
            {
                return ResolveWritableDetachedHomeDir();
            }
            return localApp;
        }

        var releaseConfig = Path.Combine(outputRoot, "config");
        if (Directory.Exists(releaseConfig))
        {
            return releaseConfig;
        }

        var outputApp = Path.Combine(outputRoot, "app");
        if (Directory.Exists(outputApp) || outputRoot.Equals(Path.GetDirectoryName(AppContext.BaseDirectory)?.TrimEnd('\\') ?? string.Empty, StringComparison.OrdinalIgnoreCase))
        {
            return outputApp;
        }
        if (Directory.Exists(Path.Combine(repoRoot, "app")))
        {
            return Path.Combine(repoRoot, "app");
        }
        return localApp;
    }

    private static string ResolveWritableDetachedHomeDir()
    {
        return Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "UgreenConnect",
            "app");
    }

    private static bool ShouldUseWritableDetachedHome(string hostDir)
    {
        if (string.IsNullOrWhiteSpace(hostDir))
        {
            return false;
        }

        var fullHostDir = Path.GetFullPath(hostDir).TrimEnd(Path.DirectorySeparatorChar);
        return IsPathUnder(fullHostDir, Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles)) ||
            IsPathUnder(fullHostDir, Environment.GetFolderPath(Environment.SpecialFolder.ProgramFilesX86));
    }

    private static bool IsPathUnder(string candidatePath, string rootPath)
    {
        if (string.IsNullOrWhiteSpace(candidatePath) || string.IsNullOrWhiteSpace(rootPath))
        {
            return false;
        }

        var fullCandidate = Path.GetFullPath(candidatePath).TrimEnd(Path.DirectorySeparatorChar);
        var fullRoot = Path.GetFullPath(rootPath).TrimEnd(Path.DirectorySeparatorChar);
        return fullCandidate.Equals(fullRoot, StringComparison.OrdinalIgnoreCase) ||
            fullCandidate.StartsWith(fullRoot + Path.DirectorySeparatorChar, StringComparison.OrdinalIgnoreCase);
    }

    private static void EnsureDetachedHomeSeeded(HostBootstrapPaths paths)
    {
        if (!ShouldUseWritableDetachedHome(Path.GetDirectoryName(paths.HostExePath) ?? string.Empty))
        {
            return;
        }

        try
        {
            Directory.CreateDirectory(paths.HomeDir);

            var hostDir = Path.GetDirectoryName(paths.HostExePath) ?? string.Empty;
            var sourceConfigDir = Path.Combine(hostDir, "config");
            var sourceAppDir = Path.Combine(hostDir, "app");
            #region debug-point acc-device-ui-empty-seed
            UiLogger.Info(
                "ACC debug seed start: " +
                $"hostDir={hostDir} " +
                $"homeDir={paths.HomeDir} " +
                $"sourceConfigDirExists={Directory.Exists(sourceConfigDir)} " +
                $"sourceAppDirExists={Directory.Exists(sourceAppDir)} " +
                $"sourceConfigYaml={DescribeDebugFile(Path.Combine(sourceConfigDir, "config.yaml"))} " +
                $"sourceMqtt={DescribeDebugFile(Path.Combine(sourceConfigDir, "mqtt-gateway.json"))} " +
                $"sourceGeoip={DescribeDebugFile(Path.Combine(sourceConfigDir, "geoip.metadb"))} " +
                $"sourceVnetMapping={DescribeDebugFile(Path.Combine(sourceConfigDir, "vnetip-mapping.json"))} " +
                $"sourceEdgeAcc={DescribeDebugFile(Path.Combine(sourceConfigDir, "edge-acc-config.json"))} " +
                $"targetConfigYamlBefore={DescribeDebugFile(Path.Combine(paths.HomeDir, "config.yaml"))} " +
                $"targetMqttBefore={DescribeDebugFile(Path.Combine(paths.HomeDir, "mqtt-gateway.json"))} " +
                $"targetGeoipBefore={DescribeDebugFile(Path.Combine(paths.HomeDir, "geoip.metadb"))} " +
                $"targetVnetMappingBefore={DescribeDebugFile(Path.Combine(paths.HomeDir, "vnetip-mapping.json"))} " +
                $"targetEdgeAccBefore={DescribeDebugFile(Path.Combine(paths.HomeDir, "edge-acc-config.json"))}");
            #endregion
            CopyIfMissing(Path.Combine(sourceConfigDir, "config.yaml"), Path.Combine(paths.HomeDir, "config.yaml"));
            CopyIfMissing(Path.Combine(sourceConfigDir, "mqtt-gateway.json"), Path.Combine(paths.HomeDir, "mqtt-gateway.json"));
            CopyIfMissing(Path.Combine(sourceConfigDir, "mqtt-gateway.prod.json"), Path.Combine(paths.HomeDir, "mqtt-gateway.prod.json"));
            CopyIfMissing(Path.Combine(sourceConfigDir, "mqtt-gateway.test.json"), Path.Combine(paths.HomeDir, "mqtt-gateway.test.json"));
            CopyIfMissing(Path.Combine(sourceConfigDir, "windows-environments.json"), Path.Combine(paths.HomeDir, "windows-environments.json"));
            CopyIfMissing(Path.Combine(sourceConfigDir, "geoip.metadb"), Path.Combine(paths.HomeDir, "geoip.metadb"));
            #region debug-point acc-device-ui-empty-seed
            UiLogger.Info(
                "ACC debug seed complete: " +
                $"homeDir={paths.HomeDir} " +
                $"targetConfigYamlAfter={DescribeDebugFile(Path.Combine(paths.HomeDir, "config.yaml"))} " +
                $"targetMqttAfter={DescribeDebugFile(Path.Combine(paths.HomeDir, "mqtt-gateway.json"))} " +
                $"targetGeoipAfter={DescribeDebugFile(Path.Combine(paths.HomeDir, "geoip.metadb"))} " +
                $"targetVnetMappingAfter={DescribeDebugFile(Path.Combine(paths.HomeDir, "vnetip-mapping.json"))} " +
                $"targetEdgeAccAfter={DescribeDebugFile(Path.Combine(paths.HomeDir, "edge-acc-config.json"))}");
            #endregion
        }
        catch (Exception ex)
        {
            UiLogger.Warn("Seed detached host writable home failed", ex);
        }
    }

    private static void CopyIfMissing(string sourcePath, string targetPath)
    {
        if (!File.Exists(sourcePath) || File.Exists(targetPath))
        {
            return;
        }

        Directory.CreateDirectory(Path.GetDirectoryName(targetPath)!);
        File.Copy(sourcePath, targetPath, overwrite: false);
    }

    private static string DescribeDebugFile(string path)
    {
        try
        {
            if (!File.Exists(path))
            {
                return "missing";
            }

            var info = new FileInfo(path);
            return $"exists:{info.Length}";
        }
        catch (Exception ex)
        {
            return $"error:{ex.GetType().Name}";
        }
    }

    private static string ResolveMQTTGatewayExe(string repoRoot, string outputRoot, string hostExe)
    {
        var envPath = Environment.GetEnvironmentVariable("MIHOMO_MQTT_GATEWAY_EXE");
        if (!string.IsNullOrWhiteSpace(envPath))
        {
            return envPath;
        }
        var hostDir = Path.GetDirectoryName(hostExe) ?? string.Empty;
        var localGateway = Path.Combine(hostDir, "UgreenConnectMQTTGateway.exe");
        if (File.Exists(localGateway))
        {
            return localGateway;
        }
        var candidates = new[]
        {
            Path.Combine(outputRoot, "bin", "UgreenConnectMQTTGateway.exe"),
            Path.Combine(repoRoot, "bin", "UgreenConnectMQTTGateway.exe"),
        };
        return candidates.FirstOrDefault(File.Exists) ?? string.Empty;
    }

    private static string TryResolveOutputRoot()
    {
        var envPath = Environment.GetEnvironmentVariable("MIHOMO_OUTPUT_ROOT");
        if (!string.IsNullOrWhiteSpace(envPath))
        {
            return envPath;
        }
        var baseDir = Path.GetFullPath(AppContext.BaseDirectory);
        var dir = new DirectoryInfo(baseDir);

        var outputDir = dir;
        while (outputDir != null)
        {
            if (string.Equals(outputDir.Name, "output", StringComparison.OrdinalIgnoreCase))
            {
                break;
            }
            outputDir = outputDir.Parent;
        }

        if (outputDir != null)
        {
            var releaseDir = Path.Combine(outputDir.FullName, "release");
            if (Directory.Exists(releaseDir))
            {
                return releaseDir;
            }
            return outputDir.FullName;
        }

        return baseDir;
    }

    private static string TryFindRepoRoot()
    {
        var dir = new DirectoryInfo(AppContext.BaseDirectory);

        var markers = new[]
        {
            Path.Combine("cmd", "mihomo-host", "main.go"),
            Path.Combine("UgreenConnectHost", "main.go"),
            Path.Combine("UgreenConnectCore", "main.go"),
        };

        while (dir != null)
        {
            foreach (var marker in markers)
            {
                if (File.Exists(Path.Combine(dir.FullName, marker)))
                {
                    return dir.FullName;
                }
            }
            dir = dir.Parent;
        }

        var baseDir = AppContext.BaseDirectory;
        var outputDir = new DirectoryInfo(baseDir);
        while (outputDir != null)
        {
            if (string.Equals(outputDir.Name, "release", StringComparison.OrdinalIgnoreCase))
            {
                return outputDir.Parent?.Parent?.FullName ?? baseDir;
            }
            outputDir = outputDir.Parent;
        }

        return baseDir;
    }

    private static string Quote(string v)
    {
        return "\"" + v.Replace("\"", "\\\"") + "\"";
    }
}
