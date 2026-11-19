package com.oceanbluecloud.ugreenconnect.network.api

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class DataplaneHealthGateTest {

    @Test
    fun buildProbeTargets_includesHeartbeat_whenAuthPresent() {
        val targets = DataplaneHealthGate.buildProbeTargets(
            remoteBaseUrl = "https://example.com",
            authHeaders = mapOf("Authorization" to "Bearer token")
        )

        assertEquals(listOf("heartbeat", "root"), targets.map { it.label })
        assertTrue(targets.first().target.normalizedPath.endsWith("/api/heartbeat"))
    }

    @Test
    fun buildProbeTargets_skipsHeartbeat_whenNoAuth() {
        val targets = DataplaneHealthGate.buildProbeTargets(
            remoteBaseUrl = "https://example.com",
            authHeaders = emptyMap()
        )

        assertEquals(listOf("root"), targets.map { it.label })
        assertEquals("/", targets.single().target.normalizedPath)
    }

    @Test
    fun reachableHttpCode_acceptsHttpResponses() {
        assertTrue(DataplaneHealthGate.isReachableHttpCode(204))
        assertTrue(DataplaneHealthGate.isReachableHttpCode(404))
        assertTrue(DataplaneHealthGate.isReachableHttpCode(502))
        assertFalse(DataplaneHealthGate.isReachableHttpCode(0))
        assertFalse(DataplaneHealthGate.isReachableHttpCode(700))
    }
}
