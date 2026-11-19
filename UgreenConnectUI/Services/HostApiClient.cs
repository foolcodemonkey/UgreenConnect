using System.Diagnostics;
using System.Net.Http.Headers;
using System.Text;
using System.Text.Json;
using UgreenConnect.Infrastructure;
using UgreenConnect.Models;

namespace UgreenConnect.Services;

public sealed class HostApiClient
{
    private readonly HttpClient _client;
    private readonly JsonSerializerOptions _jsonOptions = new() { PropertyNameCaseInsensitive = true };

    public HostApiClient(string baseAddress, string hostApiSecret)
    {
        _client = new HttpClient
        {
            BaseAddress = new Uri(baseAddress, UriKind.Absolute),
            Timeout = TimeSpan.FromSeconds(15),
        };
        SetHostSecret(hostApiSecret);
    }

    public void SetHostSecret(string secret)
    {
        _client.DefaultRequestHeaders.Authorization = null;
        if (!string.IsNullOrWhiteSpace(secret))
        {
            _client.DefaultRequestHeaders.Authorization = new AuthenticationHeaderValue("Bearer", secret);
        }
    }

    public async Task<HostStatusData?> GetHostStatusAsync(CancellationToken ct = default)
    {
        var response = await SendAsync<HostResponse<HostStatusData>>(HttpMethod.Get, "/host/status", null, ct);
        return response?.Data;
    }

    public async Task<RuntimeStatusData?> GetRuntimeStatusAsync(CancellationToken ct = default)
    {
        var response = await SendAsync<BizResponse<RuntimeStatusData>>(HttpMethod.Get, "/runtime/status", null, ct);
        return response?.Data;
    }

    public async Task<bool> ProbeHealthAsync(CancellationToken ct = default)
    {
        using var req = new HttpRequestMessage(HttpMethod.Get, "/health");
        using var resp = await _client.SendAsync(req, ct);
        return resp.IsSuccessStatusCode || resp.StatusCode == System.Net.HttpStatusCode.Unauthorized;
    }

    public async Task<HostResponse<HostStatusData>?> PostHostActionAsync(string action, CancellationToken ct = default)
    {
        return await SendAsync<HostResponse<HostStatusData>>(HttpMethod.Post, $"/host/{action}", null, ct);
    }

    public async Task<HostResponse<object>?> ShutdownHostAsync(CancellationToken ct = default)
    {
        return await SendAsync<HostResponse<object>>(HttpMethod.Post, "/host/shutdown", null, ct);
    }

    public async Task<HostResponse<HostConnectStatusData>?> ConnectAsync(CancellationToken ct = default)
    {
        return await SendAsync<HostResponse<HostConnectStatusData>>(HttpMethod.Post, "/api/host/connect", null, ct);
    }

    public async Task<HostResponse<HostConnectStatusData>?> DisconnectAsync(CancellationToken ct = default)
    {
        return await SendAsync<HostResponse<HostConnectStatusData>>(HttpMethod.Post, "/api/host/disconnect", null, ct);
    }

    public async Task<HostConnectStatusData?> GetConnectStatusAsync(CancellationToken ct = default)
    {
        return await GetConnectStatusAsync(waitForChange: false, ct);
    }

    public async Task<HostConnectStatusData?> GetConnectStatusAsync(bool waitForChange, CancellationToken ct = default)
    {
        var path = waitForChange
            ? "/api/host/status?wait=1&timeoutMs=30000"
            : "/api/host/status";
        var response = await SendAsync<HostResponse<HostConnectStatusData>>(HttpMethod.Get, path, null, ct);
        return response?.Data;
    }

    public async Task<ACCDevicesData?> GetACCDevicesAsync(CancellationToken ct = default)
    {
        var response = await SendAsync<HostResponse<ACCDevicesData>>(HttpMethod.Get, "/api/host/acc/devices", null, ct);
        return response?.Data;
    }

    public async Task<HostResponse<ACCSelectResult>?> SelectACCDeviceAsync(string sn, CancellationToken ct = default)
    {
        return await SendAsync<HostResponse<ACCSelectResult>>(HttpMethod.Post, "/api/host/acc/select", new ACCSelectRequest
        {
            SN = sn,
        }, ct);
    }

    public async Task<HostResponse<ACCSelectResult>?> ResetACCDeviceSelectionAsync(CancellationToken ct = default)
    {
        return await SendAsync<HostResponse<ACCSelectResult>>(HttpMethod.Post, "/api/host/acc/select/reset", null, ct);
    }

    public async Task<BizResponse<LoginData>?> LoginAsync(LoginRequest req, CancellationToken ct = default)
    {
        return await SendAsync<BizResponse<LoginData>>(HttpMethod.Post, "/api/login", req, ct);
    }

    public async Task<BizResponse<object>?> LogoutAsync(CancellationToken ct = default)
    {
        return await SendAsync<BizResponse<object>>(HttpMethod.Post, "/api/logout", new { }, ct);
    }

    public async Task<BizResponse<AccountInfo>?> GetAccountAsync(CancellationToken ct = default)
    {
        return await SendAsync<BizResponse<AccountInfo>>(HttpMethod.Get, "/api/account", null, ct);
    }

    public async Task<BizResponse<object>?> ChangePasswordAsync(PasswordChangeRequest req, CancellationToken ct = default)
    {
        return await SendAsync<BizResponse<object>>(HttpMethod.Post, "/api/password", req, ct);
    }

    public async Task<BizResponse<string>?> GetTerminalAsync(TerminalQuery q, CancellationToken ct = default)
    {
        var parts = new List<string>();
        if (!string.IsNullOrWhiteSpace(q.App))
        {
            parts.Add($"app={Uri.EscapeDataString(q.App)}");
        }
        parts.Add($"platform={Uri.EscapeDataString(q.Platform)}");
        parts.Add($"deviceCode={Uri.EscapeDataString(q.DeviceCode)}");
        parts.Add($"sign={Uri.EscapeDataString(q.Sign)}");

        var path = "/api/terminal?" + string.Join("&", parts);
        return await SendAsync<BizResponse<string>>(HttpMethod.Get, path, null, ct);
    }

    public async Task<BizResponse<VersionInfo>?> GetVersionAsync(string app, string platform, CancellationToken ct = default)
    {
        var path = $"/api/version/{Uri.EscapeDataString(app)}/{Uri.EscapeDataString(platform)}";
        return await SendAsync<BizResponse<VersionInfo>>(HttpMethod.Get, path, null, ct);
    }

    public async Task<HeartbeatCheckResult> HeartbeatAsync(CancellationToken ct = default)
    {
        using var req = new HttpRequestMessage(HttpMethod.Head, "/api/heartbeat");
        using var resp = await _client.SendAsync(req, ct);
        var httpStatusCode = (int)resp.StatusCode;
        var businessCode = TryParseIntHeader(resp.Headers, "code");
        var isSuccess = businessCode.HasValue ? businessCode.Value == 0 : resp.IsSuccessStatusCode;
        var message = GetHeaderValue(resp.Headers, "message")
            ?? (isSuccess ? "OK" : $"Heartbeat failed with HTTP {httpStatusCode}.");
        UiLogger.Info(
            "heartbeat local response: " +
            $"http={httpStatusCode} " +
            $"code={(businessCode.HasValue ? businessCode.Value.ToString() : "-")} " +
            $"message={message} " +
            $"success={isSuccess}");

        return new HeartbeatCheckResult
        {
            HttpStatusCode = httpStatusCode,
            BusinessCode = businessCode,
            Message = message,
            IsSuccess = isSuccess,
            ShouldInvalidateSession =
                httpStatusCode == 401 ||
                httpStatusCode == 403 ||
                (businessCode.HasValue && businessCode.Value != 0),
            IsTransientError = false,
        };
    }

    private static int? TryParseIntHeader(HttpResponseHeaders headers, string name)
    {
        var rawValue = GetHeaderValue(headers, name);
        return int.TryParse(rawValue, out var value) ? value : null;
    }

    private static string? GetHeaderValue(HttpResponseHeaders headers, string name)
    {
        if (!headers.TryGetValues(name, out var values))
        {
            return null;
        }

        foreach (var value in values)
        {
            if (!string.IsNullOrWhiteSpace(value))
            {
                return value.Split(';', 2)[0].Trim();
            }
        }

        return null;
    }

    private async Task<T?> SendAsync<T>(HttpMethod method, string path, object? payload, CancellationToken ct)
    {
        var start = Stopwatch.GetTimestamp();
        using var req = new HttpRequestMessage(method, path);
        if (payload != null)
        {
            var json = JsonSerializer.Serialize(payload, _jsonOptions);
            req.Content = new StringContent(json, Encoding.UTF8, "application/json");
            Debug.WriteLine($"[HostApiClient] request {method} {path} payloadBytes={Encoding.UTF8.GetByteCount(json)}");
        }
        else
        {
            Debug.WriteLine($"[HostApiClient] request {method} {path} payloadBytes=0");
        }

        using var resp = await _client.SendAsync(req, ct);
        var body = await resp.Content.ReadAsStringAsync(ct);
        var elapsed = (Stopwatch.GetTimestamp() - start) * 1000.0 / Stopwatch.Frequency;
        Debug.WriteLine($"[HostApiClient] response {method} {path} status={(int)resp.StatusCode} costMs={elapsed:F1} body={body}");

        if (!resp.IsSuccessStatusCode)
        {
            throw new HostApiException((int)resp.StatusCode, body);
        }
        if (string.IsNullOrWhiteSpace(body))
        {
            return default;
        }
        return JsonSerializer.Deserialize<T>(body, _jsonOptions);
    }
}

public sealed class HostApiException : Exception
{
    public int StatusCode { get; }
    public string ResponseBody { get; }

    public HostApiException(int statusCode, string responseBody)
        : base(BuildMessage(statusCode, responseBody))
    {
        StatusCode = statusCode;
        ResponseBody = responseBody;
    }

    private static string BuildMessage(int statusCode, string responseBody)
    {
        if (!string.IsNullOrWhiteSpace(responseBody))
        {
            try
            {
                var error = JsonSerializer.Deserialize<HostApiErrorEnvelope>(responseBody, new JsonSerializerOptions
                {
                    PropertyNameCaseInsensitive = true,
                });
                if (!string.IsNullOrWhiteSpace(error?.Message))
                {
                    if (!string.IsNullOrWhiteSpace(error.Detail))
                    {
                        return $"{error.Message}：{error.Detail}";
                    }
                    return error.Message!;
                }
            }
            catch
            {
            }
        }

        return $"Host API request failed with status {statusCode}";
    }
}

file sealed class HostApiErrorEnvelope
{
    public int Code { get; set; }
    public string? Message { get; set; }
    public string? Detail { get; set; }
    public string? Error { get; set; }
}
