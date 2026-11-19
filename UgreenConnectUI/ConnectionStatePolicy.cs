using System;
using System.Collections.Generic;

namespace UgreenConnect.Pages;

public enum ConnectionVisualState
{
    Normal,
    Connecting,
    Disconnecting,
    Connected,
}

public static class ConnectionStatePolicy
{
    private static readonly HashSet<string> ActiveConnectStates = new(StringComparer.OrdinalIgnoreCase)
    {
        "REGISTERING_DEVICE",
        "FETCHING_CONNECTION",
        "FETCHING_LINKS",
        "RESOLVING_NEL",
        "USING_CACHED_LOCAL_NEL",
        "HANDSHAKING_NC",
        "NC_LINK_CONNECTING",
        "BUILDING_CORE_YAML",
        "APPLYING_CORE_CONFIG",
        "DATA_PLANE_CONNECTING",
        "CONNECTED_CONTROL",
        "ROUTE_TABLE_SYNCING",
    };

    private static readonly HashSet<string> ConnectedStates = new(StringComparer.OrdinalIgnoreCase)
    {
        "CONNECTED",
        "CONNECTED_PENDING_LOCAL_NEL",
    };

    private static readonly HashSet<string> DisconnectingStates = new(StringComparer.OrdinalIgnoreCase)
    {
        "DISCONNECTING",
        "STOPPING_LINK_MANAGER",
        "STOPPING_DATA_PLANE",
        "STOPPING_CORE",
        "RESETTING_RUNTIME",
        "APPLYING_IDLE_CORE_CONFIG",
    };

    private static readonly HashSet<string> DisconnectedStates = new(StringComparer.OrdinalIgnoreCase)
    {
        "DISCONNECTED",
        "IDLE",
        "DEGRADED",
    };

    public static ConnectionVisualState ResolvePendingAction(bool isRunning)
    {
        return isRunning
            ? ConnectionVisualState.Disconnecting
            : ConnectionVisualState.Connecting;
    }

    public static ConnectionVisualState? ResolveHostState(string? state, bool connecting)
    {
        var normalizedState = state ?? string.Empty;
        if (DisconnectingStates.Contains(normalizedState))
        {
            return ConnectionVisualState.Disconnecting;
        }

        if (connecting || ActiveConnectStates.Contains(normalizedState))
        {
            return ConnectionVisualState.Connecting;
        }

        if (ConnectedStates.Contains(normalizedState))
        {
            return ConnectionVisualState.Connected;
        }

        if (DisconnectedStates.Contains(normalizedState))
        {
            return ConnectionVisualState.Normal;
        }

        return null;
    }
}
