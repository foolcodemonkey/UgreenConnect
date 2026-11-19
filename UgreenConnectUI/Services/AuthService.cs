using UgreenConnect.Infrastructure;
using UgreenConnect.Models;

namespace UgreenConnect.Services;

public sealed class AuthService
{
    private readonly HostApiClient _api;
    private readonly AppState _state;

    public AuthService(HostApiClient api, AppState state)
    {
        _api = api;
        _state = state;
    }

    public async Task<(bool Success, string Message)> LoginAsync(LoginRequest req, CancellationToken ct = default)
    {
        try
        {
            var response = await _api.LoginAsync(req, ct);
            if (response == null)
            {
                return (false, LocalizedStrings.Get("Auth.Login.EmptyResponse"));
            }
            if (response.Code != 0)
            {
                return (false, response.Message ?? LocalizedStrings.Get("Auth.Login.Failed"));
            }

            _state.IsLoggedIn = true;
            await RefreshAccountAsync(ct);
            _state.LastError = string.Empty;
            return (true, "ok");
        }
        catch (Exception ex)
        {
            _state.LastError = ex.Message;
            return (false, ex.Message);
        }
    }

    public async Task<(bool Success, string Message)> LogoutAsync(CancellationToken ct = default)
    {
        try
        {
            var response = await _api.LogoutAsync(ct);
            if (response == null)
            {
                return (false, LocalizedStrings.Get("Auth.Logout.EmptyResponse"));
            }
            if (response.Code != 0)
            {
                return (false, response.Message ?? LocalizedStrings.Get("Auth.Logout.Failed"));
            }
        }
        catch (Exception ex)
        {
            _state.LastError = ex.Message;
            return (false, ex.Message);
        }

        _state.IsLoggedIn = false;
        _state.Account = null;
        _state.LastError = string.Empty;
        return (true, "ok");
    }

    public async Task RefreshAccountAsync(CancellationToken ct = default)
    {
        var response = await _api.GetAccountAsync(ct);
        if (response?.Code == 0 && response.Data != null)
        {
            _state.Account = response.Data;
            _state.IsLoggedIn = true;
        }
    }

    public async Task<HeartbeatCheckResult> CheckHeartbeatAsync(CancellationToken ct = default)
    {
        try
        {
            var result = await _api.HeartbeatAsync(ct);
            _state.HeartbeatStatus = BuildHeartbeatStatus(result);
            if (result.IsSuccess)
            {
                UiLogger.Debug("heartbeat ok: " + DescribeHeartbeat(result));
            }
            else
            {
                UiLogger.Warn("heartbeat failed: " + DescribeHeartbeat(result));
            }
            if (result.ShouldInvalidateSession)
            {
                _state.IsLoggedIn = false;
                _state.Account = null;
                _state.LastError = string.IsNullOrWhiteSpace(result.Message)
                    ? LocalizedStrings.Get("Auth.SessionInvalid")
                    : result.Message;
                UiLogger.Warn("heartbeat invalidated session: " + DescribeHeartbeat(result));
            }
            else if (result.IsSuccess)
            {
                _state.LastError = string.Empty;
            }
            return result;
        }
        catch (Exception ex)
        {
            var result = new HeartbeatCheckResult
            {
                Message = ex.Message,
                IsSuccess = false,
                IsTransientError = IsTransientHeartbeatError(ex),
                ShouldInvalidateSession = false,
            };
            _state.HeartbeatStatus = result.IsTransientError ? "TransientError" : "Error";
            if (!result.IsTransientError)
            {
                _state.LastError = ex.Message;
                UiLogger.Error("heartbeat non-transient exception", ex);
            }
            else
            {
                UiLogger.Warn("heartbeat transient exception: " + ex.Message, ex);
            }
            return result;
        }
    }

    private static string BuildHeartbeatStatus(HeartbeatCheckResult result)
    {
        if (result.BusinessCode.HasValue)
        {
            return $"{result.HttpStatusCode}/{result.BusinessCode.Value}";
        }

        if (result.HttpStatusCode > 0)
        {
            return result.HttpStatusCode.ToString();
        }

        return result.IsTransientError ? "TransientError" : "Error";
    }

    private static bool IsTransientHeartbeatError(Exception ex)
    {
        if (ex is TaskCanceledException or TimeoutException or HttpRequestException)
        {
            return true;
        }

        var message = ex.Message.ToLowerInvariant();
        return message.Contains("timed out") ||
            message.Contains("timeout") ||
            message.Contains("failed to connect") ||
            message.Contains("no such host") ||
            message.Contains("name or service not known") ||
            message.Contains("temporary failure");
    }

    private static string DescribeHeartbeat(HeartbeatCheckResult result)
    {
        var businessCode = result.BusinessCode.HasValue ? result.BusinessCode.Value.ToString() : "-";
        var message = string.IsNullOrWhiteSpace(result.Message) ? "-" : result.Message;
        return $"http={result.HttpStatusCode} biz={businessCode} success={result.IsSuccess} invalidate={result.ShouldInvalidateSession} transient={result.IsTransientError} message={message}";
    }
}

