using System.Diagnostics;
using System.Management;
using System.Security.Cryptography;
using System.Text;
using UgreenConnect.Infrastructure;
using UgreenConnect.Models;

namespace UgreenConnect.Services;

public sealed class LoginContextService
{
    public const string AppName = "UGREEN_CONNECT";
    public const string PlatformName = "WINDOWS";
    public const byte AccountType = 3;

    private const string TerminalPlatformName = "WINDOWS";
    private const string TerminalDefaultSalt = "kzAD9x@Ei8qidEH7xMPuXh^#CX%8@!t3fl8T*&tVy36LKBthber5p68SW9H3qG^p";

    private readonly HostApiClient _api;

    public LoginContextService(HostApiClient api)
    {
        _api = api;
    }

    public async Task<LoginContext> PrepareAsync(CancellationToken ct = default)
    {
        var deviceCode = ResolveDeviceCode();
        Debug.WriteLine($"[LoginContext] prepare start app={AppName}, platform={PlatformName}, deviceCode={deviceCode}");

        var version = await ResolveVersionAsync(ct);
        var terminalCode = await ResolveTerminalCodeAsync(deviceCode, ct);

        Debug.WriteLine($"[LoginContext] prepare done version={version}, terminalCode={terminalCode}");
        return new LoginContext(AppName, PlatformName, AccountType, version, terminalCode);
    }

    private async Task<string> ResolveVersionAsync(CancellationToken ct)
    {
        var response = await _api.GetVersionAsync(AppName, PlatformName, ct);
        if (response?.Code == 0 && !string.IsNullOrWhiteSpace(response.Data?.Version))
        {
            Debug.WriteLine($"[LoginContext] version resolved: {response.Data.Version}");
            return response.Data.Version;
        }

        Debug.WriteLine($"[LoginContext] version fallback to 1.0.0, code={response?.Code}, message={response?.Message}");
        return "1.0.0";
    }

    private async Task<string> ResolveTerminalCodeAsync(string deviceCode, CancellationToken ct)
    {
        var salt = TerminalDefaultSalt;
        const string saltSource = "fixed";

        var sign = BuildTerminalSign(AppName, TerminalPlatformName, deviceCode, salt);
        Debug.WriteLine($"[LoginContext] terminal request app={AppName}, platform={TerminalPlatformName}, deviceCode={deviceCode}, signPrefix={sign[..8]}, saltSource={saltSource}");

        var response = await _api.GetTerminalAsync(new TerminalQuery
        {
            App = AppName,
            Platform = TerminalPlatformName,
            DeviceCode = deviceCode,
            Sign = sign,
        }, ct);

        if (response?.Code == 0 && !string.IsNullOrWhiteSpace(response.Data))
        {
            Debug.WriteLine($"[LoginContext] terminal resolved: {response.Data}");
            return response.Data;
        }

        Debug.WriteLine($"[LoginContext] terminal failed code={response?.Code}, message={response?.Message}, app={AppName}, platform={TerminalPlatformName}, deviceCode={deviceCode}");
        throw new InvalidOperationException(LocalizedStrings.Format(
            "LoginContext.TerminalFailed",
            response?.Code,
            response?.Message ?? "empty",
            AppName,
            TerminalPlatformName,
            deviceCode));
    }

    private static string BuildTerminalSign(string app, string platform, string deviceCode, string salt)
    {
        var raw = app + platform + deviceCode + salt;
        var bytes = Encoding.UTF8.GetBytes(raw);
        var hash = MD5.HashData(bytes);
        return Convert.ToHexString(hash).ToLowerInvariant();
    }

    private static string ResolveDeviceCode()
    {
        var bios = QueryWmiSerial("SELECT SerialNumber FROM Win32_BIOS", "SerialNumber");
        if (!string.IsNullOrWhiteSpace(bios))
        {
            return bios;
        }

        var board = QueryWmiSerial("SELECT SerialNumber FROM Win32_BaseBoard", "SerialNumber");
        if (!string.IsNullOrWhiteSpace(board))
        {
            return board;
        }

        return Environment.MachineName;
    }

    private static string QueryWmiSerial(string query, string property)
    {
        try
        {
            using var searcher = new ManagementObjectSearcher(query);
            foreach (var item in searcher.Get())
            {
                var value = item[property]?.ToString()?.Trim();
                if (!string.IsNullOrWhiteSpace(value))
                {
                    return value;
                }
            }
        }
        catch
        {
            // ignore and fallback
        }

        return string.Empty;
    }
}

public sealed record LoginContext(string App, string Platform, byte AccountType, string Version, string TerminalCode);
