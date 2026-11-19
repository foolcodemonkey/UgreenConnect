package com.oceanbluecloud.ugreenconnect.network.api

import org.junit.Assert.assertEquals
import org.junit.Test

class HostConnectApiTest {

    @Test
    fun classifyDataplaneStatus_returnsConnected_whenAttached() {
        val status = HostConnectStatusData(
            state = "CONNECTED",
            androidTunAttachReady = true,
            routeTableReady = true,
            androidTunAttachMode = "attached"
        )

        assertEquals(
            HostConnectApi.AndroidDataplaneDecision.CONNECTED,
            HostConnectApi.classifyAndroidDataplaneStatus(status)
        )
    }

    @Test
    fun classifyDataplaneStatus_returnsFailed_forIdleState() {
        val status = HostConnectStatusData(
            state = "IDLE",
            androidTunAttachReady = false,
            routeTableReady = false,
            androidTunAttachMode = "full"
        )

        assertEquals(
            HostConnectApi.AndroidDataplaneDecision.FAILED,
            HostConnectApi.classifyAndroidDataplaneStatus(status)
        )
    }

    @Test
    fun classifyDataplaneStatus_returnsFailed_forDegradedState() {
        val status = HostConnectStatusData(
            state = "DEGRADED",
            androidTunAttachReady = false,
            routeTableReady = true,
            androidTunAttachMode = "full"
        )

        assertEquals(
            HostConnectApi.AndroidDataplaneDecision.FAILED,
            HostConnectApi.classifyAndroidDataplaneStatus(status)
        )
    }

    @Test
    fun classifyDataplaneStatus_returnsWaiting_forConnectedControl() {
        val status = HostConnectStatusData(
            state = "CONNECTED_CONTROL",
            androidTunAttachReady = true,
            routeTableReady = true,
            androidTunAttachMode = "full"
        )

        assertEquals(
            HostConnectApi.AndroidDataplaneDecision.WAITING,
            HostConnectApi.classifyAndroidDataplaneStatus(status)
        )
    }

    @Test
    fun classifyConnectPollStatus_returnsAttachReady_whenTunAttachReady() {
        val status = HostConnectStatusData(
            state = "CONNECTED_CONTROL",
            androidTunAttachReady = true,
            routeTableReady = true,
            androidTunAttachMode = "full"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.RETURN_ATTACH_READY,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = true,
                elapsedMs = 2_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_returnsConnected_whenDataplaneReady() {
        val status = HostConnectStatusData(
            state = "CONNECTED",
            androidTunAttachReady = true,
            routeTableReady = true,
            androidTunAttachMode = "attached"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.RETURN_CONNECTED,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = true,
                elapsedMs = 2_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_returnsFailure_forDegradedState() {
        val status = HostConnectStatusData(
            state = "DEGRADED",
            androidTunAttachReady = false,
            routeTableReady = true,
            androidTunAttachMode = "full"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.RETURN_FAILURE,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = true,
                elapsedMs = 2_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_returnsFailure_forIdleAfterProgress() {
        val status = HostConnectStatusData(
            state = "IDLE",
            androidTunAttachReady = false,
            routeTableReady = false,
            androidTunAttachMode = "full"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.RETURN_FAILURE,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = true,
                elapsedMs = 1_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_returnsFailure_forIdleAfterGraceWindow() {
        val status = HostConnectStatusData(
            state = "DISCONNECTED",
            androidTunAttachReady = false,
            routeTableReady = false,
            androidTunAttachMode = "full"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.RETURN_FAILURE,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = false,
                elapsedMs = 6_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_keepsWaiting_forInitialIdleWithinGraceWindow() {
        val status = HostConnectStatusData(
            state = "IDLE",
            androidTunAttachReady = false,
            routeTableReady = false,
            androidTunAttachMode = "full"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.KEEP_WAITING,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = false,
                elapsedMs = 2_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_keepsWaiting_forIntermediateState() {
        val status = HostConnectStatusData(
            state = "NC_LINK_CONNECTING",
            androidTunAttachReady = false,
            routeTableReady = true,
            androidTunAttachMode = "full"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.KEEP_WAITING,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = true,
                elapsedMs = 4_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_returnsFailure_whenRoutePendingIsNoLongerConnecting() {
        val status = HostConnectStatusData(
            state = "ROUTE_TABLE_SYNCING",
            errorCode = "ROUTE_TABLE_PENDING",
            errorMessage = "attempt=2 err=route pending: no_export_sn_from_acc",
            connecting = false,
            androidTunAttachReady = false,
            routeTableReady = false,
            androidTunAttachMode = "stub",
            androidTunAttachBlockReason = "attempt=2 err=route pending: no_export_sn_from_acc"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.RETURN_FAILURE,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = true,
                elapsedMs = 8_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_keepsWaiting_whenRoutePendingIsStillConnecting() {
        val status = HostConnectStatusData(
            state = "ROUTE_TABLE_SYNCING",
            errorCode = "ROUTE_TABLE_PENDING",
            errorMessage = "attempt=1 err=route pending: local nel not ready",
            connecting = true,
            androidTunAttachReady = false,
            routeTableReady = false,
            androidTunAttachMode = "stub",
            androidTunAttachBlockReason = "attempt=1 err=route pending: local nel not ready"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.KEEP_WAITING,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = true,
                elapsedMs = 4_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_returnsFailure_whenLocalNelPendingIsNoLongerConnecting() {
        val status = HostConnectStatusData(
            state = "CONNECTED_CONTROL",
            errorCode = "LOCAL_NEL_PENDING",
            errorMessage = "attempt=2 err=route pending: local nel not ready",
            connecting = false,
            androidTunAttachReady = false,
            routeTableReady = false,
            localNELReady = false,
            routeFinalizeWaitingOn = "local_nel",
            androidTunAttachMode = "stub",
            androidTunAttachBlockReason = "attempt=2 err=route pending: local nel not ready"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.RETURN_FAILURE,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = true,
                elapsedMs = 8_000L
            )
        )
    }

    @Test
    fun classifyConnectPollStatus_keepsWaiting_whenLocalNelPendingIsStillConnecting() {
        val status = HostConnectStatusData(
            state = "CONNECTED_CONTROL",
            errorCode = "LOCAL_NEL_PENDING",
            errorMessage = "waiting for local NEL before route finalize",
            connecting = true,
            androidTunAttachReady = false,
            routeTableReady = false,
            localNELReady = false,
            routeFinalizeWaitingOn = "local_nel",
            androidTunAttachMode = "stub",
            androidTunAttachBlockReason = "waiting for local NEL before route finalize"
        )

        assertEquals(
            HostConnectApi.ConnectPollDecision.KEEP_WAITING,
            HostConnectApi.classifyConnectPollStatus(
                status = status,
                sawConnectProgress = true,
                elapsedMs = 1_500L
            )
        )
    }
}
