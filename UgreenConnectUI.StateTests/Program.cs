using UgreenConnect.Pages;

var failures = new List<string>();

Check(
    "running action",
    ConnectionVisualState.Disconnecting,
    ConnectionStatePolicy.ResolvePendingAction(isRunning: true));
Check(
    "stopped action",
    ConnectionVisualState.Connecting,
    ConnectionStatePolicy.ResolvePendingAction(isRunning: false));

foreach (var state in new[]
         {
             "DISCONNECTING",
             "STOPPING_LINK_MANAGER",
             "STOPPING_DATA_PLANE",
             "STOPPING_CORE",
             "RESETTING_RUNTIME",
             "APPLYING_IDLE_CORE_CONFIG",
         })
{
    Check(
        $"host state {state}",
        ConnectionVisualState.Disconnecting,
        ConnectionStatePolicy.ResolveHostState(state, connecting: false));
}

Check(
    "disconnect wins over stale connecting flag",
    ConnectionVisualState.Disconnecting,
    ConnectionStatePolicy.ResolveHostState("DISCONNECTING", connecting: true));
Check(
    "connected host state",
    ConnectionVisualState.Connected,
    ConnectionStatePolicy.ResolveHostState("CONNECTED", connecting: false));
Check(
    "disconnected host state",
    ConnectionVisualState.Normal,
    ConnectionStatePolicy.ResolveHostState("DISCONNECTED", connecting: false));

var repositoryRoot = Path.GetFullPath(Path.Combine(AppContext.BaseDirectory, "..", "..", "..", ".."));
var connectionPagePath = Path.Combine(repositoryRoot, "UgreenConnectUI", "Pages", "ConnectionPage.xaml");
var connectionPageCodePath = Path.Combine(repositoryRoot, "UgreenConnectUI", "Pages", "ConnectionPage.xaml.cs");
var connectionPage = File.ReadAllText(connectionPagePath);
var connectionPageCode = File.ReadAllText(connectionPageCodePath);

CheckCondition(
    "transition progress ring is rendered inside the center action",
    connectionPage.Contains("<ProgressRing", StringComparison.Ordinal) &&
    connectionPage.Contains("CenterProgressVisibility", StringComparison.Ordinal));
CheckCondition(
    "transition states keep the normal outer circle",
    !connectionPageCode.Contains("CenterCircleSource = \"ms-appx:///Assets/ConnectingCircle.svg\"", StringComparison.Ordinal));
CheckCondition(
    "obsolete standalone background layer is removed",
    !connectionPage.Contains("ConnectionCircleBackground.svg", StringComparison.Ordinal));

if (failures.Count > 0)
{
    foreach (var failure in failures)
    {
        Console.Error.WriteLine(failure);
    }

    return 1;
}

Console.WriteLine("Connection state regression tests passed.");
return 0;

void Check(string name, ConnectionVisualState expected, ConnectionVisualState? actual)
{
    if (actual != expected)
    {
        failures.Add($"{name}: expected {expected}, got {actual?.ToString() ?? "null"}");
    }
}

void CheckCondition(string name, bool condition)
{
    if (!condition)
    {
        failures.Add($"{name}: condition was false");
    }
}
