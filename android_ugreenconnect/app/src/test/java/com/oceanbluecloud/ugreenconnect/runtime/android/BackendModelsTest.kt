package com.oceanbluecloud.ugreenconnect.runtime.android

import com.oceanbluecloud.ugreenconnect.network.api.HostConnectStatusData
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class BackendModelsTest {

    @Test
    fun toBackendStatus_mapsAttachReadyWithoutDataplane() {
        val hostStatus = HostConnectStatusData(
            state = "CONNECTED_CONTROL",
            androidTunAttachReady = true,
            routeTableReady = true,
            androidTunAttachMode = "full"
        )

        val status = hostStatus.toBackendStatus()

        assertTrue(status.controlPlaneConnected)
        assertTrue(status.tunAttachReady)
        assertFalse(status.dataplaneReady)
        assertEquals("CONNECTED_CONTROL", status.backendState)
        assertEquals("full", status.attachMode)
    }

    @Test
    fun toBackendStatus_mapsAttachedDataplane() {
        val hostStatus = HostConnectStatusData(
            state = "CONNECTED",
            androidTunAttachReady = true,
            routeTableReady = true,
            androidTunAttachMode = "attached"
        )

        val status = hostStatus.toBackendStatus()

        assertTrue(status.controlPlaneConnected)
        assertTrue(status.tunAttachReady)
        assertTrue(status.dataplaneReady)
        assertEquals("CONNECTED", status.backendState)
    }

    @Test
    fun toBackendStatus_prefersAttachBlockReasonForErrorMessage() {
        val hostStatus = HostConnectStatusData(
            state = "CONNECTED_CONTROL",
            errorCode = "LOCAL_NEL_PENDING",
            errorMessage = "generic",
            localNELPendingReason = "local nel not ready",
            androidTunAttachBlockReason = "route pending"
        )

        val status = hostStatus.toBackendStatus()

        assertEquals("LOCAL_NEL_PENDING", status.errorCode)
        assertEquals("route pending", status.errorMessage)
    }

    @Test
    fun toRestoreSnapshot_mapsAppProcessRecreateWithEstablishedVpnToDataplane() {
        val status = BackendStatus(
            controlPlaneConnected = true,
            tunAttachReady = true,
            dataplaneReady = true,
            backendState = "CONNECTED",
            summary = "connected"
        )

        val snapshot = status.toRestoreSnapshot(vpnEstablished = true)

        assertEquals(AndroidConnectionPhase.ConnectedDataplane, snapshot.phase)
        assertTrue(snapshot.dataplaneReady)
        assertEquals("CONNECTED", snapshot.backendState)
    }

    @Test
    fun toRestoreSnapshot_mapsVpnRevokedToControlOnlyWithoutAutoRepair() {
        val status = BackendStatus(
            controlPlaneConnected = true,
            tunAttachReady = true,
            dataplaneReady = true,
            backendState = "CONNECTED",
            summary = "connected"
        )

        val snapshot = status.toRestoreSnapshot(vpnEstablished = false)

        assertEquals(AndroidConnectionPhase.ConnectedControlOnly, snapshot.phase)
        assertFalse(snapshot.dataplaneReady)
    }

    @Test
    fun toRestoreSnapshot_mapsHostAliveButDataplaneDetachedToControlOnly() {
        val status = BackendStatus(
            controlPlaneConnected = true,
            tunAttachReady = true,
            dataplaneReady = false,
            backendState = "CONNECTED_CONTROL",
            summary = "attach ready"
        )

        val snapshot = status.toRestoreSnapshot(vpnEstablished = true)

        assertEquals(AndroidConnectionPhase.ConnectedControlOnly, snapshot.phase)
        assertFalse(snapshot.dataplaneReady)
        assertEquals("CONNECTED_CONTROL", snapshot.backendState)
    }

    @Test
    fun toRestoreSnapshot_mapsBackendErrorToFailed() {
        val status = BackendStatus(
            controlPlaneConnected = false,
            tunAttachReady = false,
            dataplaneReady = false,
            backendState = "FAILED",
            summary = "runtime error",
            errorMessage = "runtime error"
        )

        val snapshot = status.toRestoreSnapshot(vpnEstablished = false)

        assertEquals(AndroidConnectionPhase.Failed, snapshot.phase)
        assertEquals("runtime error", snapshot.lastError)
    }

    @Test
    fun vpnServiceRuntimeSnapshot_defaultsToCleanIdleDisconnectedState() {
        val snapshot = VpnServiceRuntimeSnapshot()

        assertEquals(VpnServiceRuntimeLifecycle.Idle, snapshot.lifecycle)
        assertEquals(RuntimeCleanupState.Clean, snapshot.cleanupState)
        assertFalse(snapshot.controlPlaneReady)
        assertFalse(snapshot.tunEstablished)
        assertFalse(snapshot.tunAttachReady)
        assertFalse(snapshot.dataplaneReady)
    }

    @Test
    fun toVpnServiceRuntimeSnapshot_requiresTunForDataplaneReady() {
        val status = BackendStatus(
            controlPlaneConnected = true,
            tunAttachReady = true,
            dataplaneReady = true,
            backendState = "CONNECTED",
            summary = "connected"
        )

        val snapshot = status.toVpnServiceRuntimeSnapshot(tunEstablished = false)

        assertEquals(VpnServiceRuntimeLifecycle.ConnectedControlOnly, snapshot.lifecycle)
        assertTrue(snapshot.controlPlaneReady)
        assertTrue(snapshot.tunAttachReady)
        assertFalse(snapshot.dataplaneReady)
    }

    @Test
    fun toConnectionSnapshot_mapsVpnServiceDataplaneSnapshot() {
        val snapshot = VpnServiceRuntimeSnapshot(
            lifecycle = VpnServiceRuntimeLifecycle.ConnectedDataplane,
            controlPlaneReady = true,
            tunEstablished = true,
            tunAttachReady = true,
            dataplaneReady = true,
            backendState = "CONNECTED",
            summary = "connected"
        )

        val connectionSnapshot = snapshot.toConnectionSnapshot()

        assertEquals(AndroidConnectionPhase.ConnectedDataplane, connectionSnapshot.phase)
        assertTrue(connectionSnapshot.dataplaneReady)
        assertEquals("CONNECTED", connectionSnapshot.backendState)
    }
}
