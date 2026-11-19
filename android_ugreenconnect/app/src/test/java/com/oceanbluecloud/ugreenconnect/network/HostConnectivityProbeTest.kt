package com.oceanbluecloud.ugreenconnect.network

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class HostConnectivityProbeTest {

    @Test
    fun hostReachable_whenHealthSucceeds() {
        val health = ApiResult.Success(
            data = "ok",
            code = 200,
            headers = emptyMap()
        )

        assertTrue(HostConnectivityProbe.isHostReachable(health))
    }

    @Test
    fun hostReachable_whenHealth404ButHostStatusSucceeds() {
        val health = ApiResult.Failure(code = 404, message = "Not Found")
        val hostStatus = ApiResult.Success(
            data = """{"status":"ok"}""",
            code = 200,
            headers = emptyMap()
        )

        assertTrue(HostConnectivityProbe.isHostReachable(health, hostStatus))
    }

    @Test
    fun hostNotReachable_whenHealthFailsWithoutFallback() {
        val health = ApiResult.Failure(code = 500, message = "Server Error")
        val hostStatus = ApiResult.Success(
            data = """{"status":"ok"}""",
            code = 200,
            headers = emptyMap()
        )

        assertFalse(HostConnectivityProbe.isHostReachable(health, hostStatus))
    }

    @Test
    fun hostNotReachable_whenFallbackAlsoFails() {
        val health = ApiResult.Failure(code = 404, message = "Not Found")
        val hostStatus = ApiResult.Failure(code = 503, message = "Unavailable")

        assertFalse(HostConnectivityProbe.isHostReachable(health, hostStatus))
    }
}
