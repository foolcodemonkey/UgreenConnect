using UgreenConnect.Infrastructure;
using System.Collections.Generic;
using System.Text.Json.Serialization;

namespace UgreenConnect.Models;

public sealed class HostResponse<T>
{
    [JsonPropertyName("status")]
    public string Status { get; set; } = string.Empty;

    [JsonPropertyName("message")]
    public string? Message { get; set; }

    [JsonPropertyName("data")]
    public T? Data { get; set; }
}

public sealed class BizResponse<T>
{
    [JsonPropertyName("code")]
    public int Code { get; set; }

    [JsonPropertyName("message")]
    public string? Message { get; set; }

    [JsonPropertyName("data")]
    public T? Data { get; set; }
}

public sealed class HeartbeatCheckResult
{
    public int HttpStatusCode { get; init; }
    public int? BusinessCode { get; init; }
    public string Message { get; init; } = string.Empty;
    public bool IsSuccess { get; init; }
    public bool ShouldInvalidateSession { get; init; }
    public bool IsTransientError { get; init; }
}

public sealed class HostStatusData
{
    [JsonPropertyName("hostPid")]
    public int HostPid { get; set; }

    [JsonPropertyName("corePid")]
    public int CorePid { get; set; }

    [JsonPropertyName("state")]
    public string State { get; set; } = "INIT";

    [JsonPropertyName("controllerType")]
    public string ControllerType { get; set; } = string.Empty;

    [JsonPropertyName("controllerAddr")]
    public string ControllerAddr { get; set; } = string.Empty;

    [JsonPropertyName("restartCount")]
    public int RestartCount { get; set; }

    [JsonPropertyName("lastError")]
    public string? LastError { get; set; }

    [JsonPropertyName("hostApiReady")]
    public bool HostApiReady { get; set; }

    [JsonPropertyName("coreReady")]
    public bool CoreReady { get; set; }

    [JsonPropertyName("mqttReady")]
    public bool MqttReady { get; set; }

    [JsonPropertyName("ready")]
    public bool Ready { get; set; }

    [JsonPropertyName("bootstrapPhase")]
    public string BootstrapPhase { get; set; } = string.Empty;

    [JsonPropertyName("bootstrapError")]
    public string? BootstrapError { get; set; }

    [JsonPropertyName("bootstrapUpdatedAt")]
    public DateTime BootstrapUpdatedAt { get; set; }
}

public sealed class RuntimeStatusData
{
    [JsonPropertyName("hostState")]
    public string HostState { get; set; } = "INIT";

    [JsonPropertyName("coreState")]
    public string CoreState { get; set; } = "IDLE";

    [JsonPropertyName("loginState")]
    public bool LoginState { get; set; }

    [JsonPropertyName("lastError")]
    public string? LastError { get; set; }

    [JsonPropertyName("updatedAt")]
    public DateTime UpdatedAt { get; set; }

    [JsonPropertyName("corePid")]
    public int CorePid { get; set; }

    [JsonPropertyName("hostPid")]
    public int HostPid { get; set; }

    [JsonPropertyName("controller")]
    public string Controller { get; set; } = string.Empty;

    [JsonPropertyName("controllerTy")]
    public string ControllerType { get; set; } = string.Empty;

    [JsonPropertyName("hostApiReady")]
    public bool HostApiReady { get; set; }

    [JsonPropertyName("coreReady")]
    public bool CoreReady { get; set; }

    [JsonPropertyName("mqttReady")]
    public bool MqttReady { get; set; }

    [JsonPropertyName("ready")]
    public bool Ready { get; set; }

    [JsonPropertyName("bootstrapPhase")]
    public string BootstrapPhase { get; set; } = string.Empty;

    [JsonPropertyName("bootstrapError")]
    public string? BootstrapError { get; set; }
}

public sealed class HostConnectStatusData
{
    [JsonPropertyName("state")]
    public string State { get; set; } = "IDLE";

    [JsonPropertyName("errorCode")]
    public string? ErrorCode { get; set; }

    [JsonPropertyName("errorMessage")]
    public string? ErrorMessage { get; set; }

    [JsonPropertyName("updatedAt")]
    public DateTimeOffset UpdatedAt { get; set; }

    [JsonPropertyName("connecting")]
    public bool Connecting { get; set; }

    [JsonPropertyName("accSN")]
    public string? AccSN { get; set; }

    [JsonPropertyName("accGroupLabel")]
    public string? AccGroupLabel { get; set; }
}

public sealed class ACCDevicesData
{
    [JsonPropertyName("selectedSN")]
    public string? SelectedSN { get; set; }

    [JsonPropertyName("defaultSN")]
    public string? DefaultSN { get; set; }

    [JsonPropertyName("updatedAt")]
    public DateTime UpdatedAt { get; set; }

    [JsonPropertyName("devices")]
    public List<ACCDeviceItem> Devices { get; set; } = new();
}

public sealed class ACCDeviceItem
{
    [JsonPropertyName("sn")]
    public string SN { get; set; } = string.Empty;

    [JsonPropertyName("code")]
    public string Code { get; set; } = string.Empty;

    [JsonPropertyName("isDefault")]
    public bool IsDefault { get; set; }

    [JsonPropertyName("isSelected")]
    public bool IsSelected { get; set; }

    [JsonPropertyName("source")]
    public string? Source { get; set; }

    [JsonPropertyName("routeStatus")]
    public string? RouteStatus { get; set; }

    [JsonPropertyName("routeLabel")]
    public uint RouteLabel { get; set; }

    [JsonPropertyName("error")]
    public string? Error { get; set; }

    [JsonIgnore]
    public string DisplayCode => string.IsNullOrWhiteSpace(Code) ? SN : Code;

    [JsonIgnore]
    public string DisplayStatus
    {
        get
        {
            if (IsSelected)
            {
                return RouteStatus switch
                {
                    "ok" => LocalizedStrings.Get("ACCDevice.Status.Selected"),
                    "failed" => LocalizedStrings.Get("ACCDevice.Status.Failed"),
                    _ => LocalizedStrings.Get("ACCDevice.Status.Switching"),
                };
            }

            if (IsDefault)
            {
                return LocalizedStrings.Get("ACCDevice.Status.Default");
            }

            return RouteStatus switch
            {
                "ok" => LocalizedStrings.Get("ACCDevice.Status.Available"),
                "failed" => LocalizedStrings.Get("ACCDevice.Status.Failed"),
                "pending" => LocalizedStrings.Get("ACCDevice.Status.Pending"),
                _ => string.Empty,
            };
        }
    }

    [JsonIgnore]
    public string SelectionMarker => IsSelected ? "●" : "○";
}

public sealed class ACCSelectRequest
{
    [JsonPropertyName("sn")]
    public string SN { get; set; } = string.Empty;
}

public sealed class ACCSelectResult
{
    [JsonPropertyName("selectedSN")]
    public string? SelectedSN { get; set; }

    [JsonPropertyName("routeStatus")]
    public string? RouteStatus { get; set; }
}

public sealed class LoginRequest
{
    [JsonPropertyName("app")]
    public string App { get; set; } = "UGREEN_CONNECT";

    [JsonPropertyName("enterprise")]
    public string? Enterprise { get; set; }

    [JsonPropertyName("accountType")]
    public byte AccountType { get; set; }

    [JsonPropertyName("username")]
    public string Username { get; set; } = string.Empty;

    [JsonPropertyName("password")]
    public string Password { get; set; } = string.Empty;

    [JsonPropertyName("platform")]
    public string Platform { get; set; } = "WINDOWS";

    [JsonPropertyName("terminalCode")]
    public string TerminalCode { get; set; } = string.Empty;

    [JsonPropertyName("version")]
    public string Version { get; set; } = "1.0.0";

    [JsonPropertyName("publicIp")]
    public string? PublicIp { get; set; }
}

public sealed class LoginData
{
    [JsonPropertyName("accessToken")]
    public string AccessToken { get; set; } = string.Empty;

    [JsonPropertyName("refreshToken")]
    public string RefreshToken { get; set; } = string.Empty;

    [JsonPropertyName("expireIn")]
    public int ExpireIn { get; set; }
}

public sealed class AccountInfo
{
    [JsonPropertyName("accountId")]
    public int AccountId { get; set; }

    [JsonPropertyName("accountName")]
    public string AccountName { get; set; } = string.Empty;

    [JsonPropertyName("accountType")]
    public int AccountType { get; set; }

    [JsonPropertyName("clientId")]
    public int ClientId { get; set; }

    [JsonPropertyName("loginTime")]
    public long LoginTime { get; set; }
}

public sealed class PasswordChangeRequest
{
    [JsonPropertyName("oldPassword")]
    public string OldPassword { get; set; } = string.Empty;

    [JsonPropertyName("newPassword")]
    public string NewPassword { get; set; } = string.Empty;

    [JsonPropertyName("confirmPassword")]
    public string ConfirmPassword { get; set; } = string.Empty;
}

public sealed class TerminalQuery
{
    [JsonPropertyName("app")]
    public string App { get; set; } = "UGREEN_CONNECT";

    [JsonPropertyName("platform")]
    public string Platform { get; set; } = "WINDOWS";

    [JsonPropertyName("deviceCode")]
    public string DeviceCode { get; set; } = string.Empty;

    [JsonPropertyName("sign")]
    public string Sign { get; set; } = string.Empty;
}

public sealed class VersionInfo
{
    [JsonPropertyName("minVersion")]
    public string? MinVersion { get; set; }

    [JsonPropertyName("name")]
    public string? Name { get; set; }

    [JsonPropertyName("version")]
    public string? Version { get; set; }

    [JsonPropertyName("url")]
    public string? Url { get; set; }

    [JsonPropertyName("createTime")]
    public long CreateTime { get; set; }
}
