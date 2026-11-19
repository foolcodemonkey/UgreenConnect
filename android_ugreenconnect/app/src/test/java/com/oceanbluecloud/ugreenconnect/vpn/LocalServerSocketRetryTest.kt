package com.oceanbluecloud.ugreenconnect.vpn

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.IOException

class LocalServerSocketRetryTest {

    @Test
    fun shouldRetryLocalServerSocketBind_returnsTrue_forAddressInUse() {
        assertTrue(
            shouldRetryLocalServerSocketBind(IOException("Address already in use"))
        )
    }

    @Test
    fun shouldRetryLocalServerSocketBind_returnsFalse_forOtherErrors() {
        assertFalse(
            shouldRetryLocalServerSocketBind(IOException("Permission denied"))
        )
    }

    @Test
    fun bindLocalServerSocketWithRetry_retriesAndSucceeds_forAddressInUse() {
        var attempts = 0

        val result = bindLocalServerSocketWithRetry(retryCount = 3, retryDelayMs = 0) {
            attempts += 1
            if (attempts < 3) {
                throw IOException("Address already in use")
            }
            "ok"
        }

        assertEquals("ok", result)
        assertEquals(3, attempts)
    }

    @Test(expected = IOException::class)
    fun bindLocalServerSocketWithRetry_doesNotRetry_forNonRetryableError() {
        bindLocalServerSocketWithRetry(retryCount = 3, retryDelayMs = 0) {
            throw IOException("Permission denied")
        }
    }

    @Test(expected = IOException::class)
    fun bindLocalServerSocketWithRetry_throwsAfterRetryLimit() {
        bindLocalServerSocketWithRetry(retryCount = 2, retryDelayMs = 0) {
            throw IOException("Address already in use")
        }
    }
}
