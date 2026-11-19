package com.oceanbluecloud.ugreenconnect.network.api

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class HostApiModelsTest {

    @Test
    fun controlReady_isTrue_forConnectedControl() {
        val status = HostConnectStatusData(
            state = "CONNECTED_CONTROL",
            androidTunAttachReady = false,
            routeTableReady = true,
            androidTunAttachMode = "full"
        )

        assertTrue(status.isControlPlaneReady())
        assertFalse(status.isAndroidDataplaneConnected())
        assertEquals("CONTROL_READY", status.connectionPhase())
    }

    @Test
    fun attachReady_phaseWins_beforeDataplaneConnected() {
        val status = HostConnectStatusData(
            state = "CONNECTED_CONTROL",
            androidTunAttachReady = true,
            routeTableReady = true,
            androidTunAttachMode = "full"
        )

        assertTrue(status.isAndroidTunAttachReadyNow())
        assertFalse(status.isAndroidDataplaneConnected())
        assertEquals("DATAPLANE_ATTACH_READY", status.connectionPhase())
    }

    @Test
    fun dataplaneConnected_requiresAttachedMode() {
        // After fix for task 10.1: isAndroidDataplaneConnected only checks attachMode,
        // not state. This allows native runtime path (where Core attaches TUN before
        // Host finishes control-plane) to report dataplaneReady=true even when Host
        // is still in FETCHING_LINKS.
        val attached = HostConnectStatusData(
            state = "CONNECTED",
            androidTunAttachReady = true,
            routeTableReady = true,
            androidTunAttachMode = "attached"
        )
        val notAttached = attached.copy(androidTunAttachMode = "full")

        assertTrue(attached.isAndroidDataplaneConnected())
        assertEquals("DATAPLANE_CONNECTED", attached.connectionPhase())
        assertFalse(notAttached.isAndroidDataplaneConnected())
    }

    @Test
    fun dataplaneConnected_trueWhenAttachedEvenIfStateFetchingLinks() {
        // Native runtime path: Core bridge is attached but Host control-plane is still
        // in an intermediate state (e.g. MQTT reconnect causing FETCHING_LINKS).
        // attachMode=attached means data is flowing, so dataplaneReady should be true.
        val status = HostConnectStatusData(
            state = "FETCHING_LINKS",
            androidTunAttachReady = false,
            routeTableReady = false,
            androidTunAttachMode = "attached"
        )

        assertTrue(status.isAndroidDataplaneConnected())
        assertEquals("DATAPLANE_CONNECTED", status.connectionPhase())
    }

    @Test
    fun parseHostConnectStatusData_readsAttachFields() {
        val body = """
            {
              "status":"ok",
              "data":{
                "state":"CONNECTED",
                "errorCode":"",
                "errorMessage":"",
                "updatedAt":"2026-06-22T10:00:00Z",
                "connecting":false,
                "androidTunAttachReady":true,
                "routeTableReady":true,
                "localNELReady":true,
                "localNELUpdatedAt":"2026-06-22T10:00:00Z",
                "localNELPendingReason":"",
                "routeFinalizeWaitingOn":"",
                "androidTunAttachMode":"attached",
                "androidTunAttachBlockReason":""
              }
            }
        """.trimIndent()

        val parsed = parseHostConnectStatusData(body)

        requireNotNull(parsed)
        assertEquals("CONNECTED", parsed.state)
        assertEquals(false, parsed.connecting)
        assertTrue(parsed.localNELReady)
        assertEquals("2026-06-22T10:00:00Z", parsed.localNELUpdatedAt)
        assertTrue(parsed.isAndroidDataplaneConnected())
        assertEquals("DATAPLANE_CONNECTED", parsed.connectionPhase())
    }

    @Test
    fun debugSummary_prefersLocalNelPendingReason_beforeGenericErrorMessage() {
        val status = HostConnectStatusData(
            state = "CONNECTED_CONTROL",
            errorCode = "LOCAL_NEL_PENDING",
            errorMessage = "generic error",
            localNELPendingReason = "attempt=1 err=route pending: local nel not ready"
        )

        val summary = status.debugSummary()

        assertTrue(summary.contains("localNELReady=false"))
        assertTrue(summary.contains("attempt=1 err=route pending: local nel not ready"))
    }
}
