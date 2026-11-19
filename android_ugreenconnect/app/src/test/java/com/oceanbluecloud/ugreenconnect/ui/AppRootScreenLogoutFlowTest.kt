package com.oceanbluecloud.ugreenconnect.ui

import android.content.Context
import android.content.ContextWrapper
import com.oceanbluecloud.ugreenconnect.runtime.android.BackendResult
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class AppRootScreenLogoutFlowTest {

    @Test
    fun cleanupThenHostLogoutRunsCleanupBeforeHostLogout() = runBlocking {
        val calls = mutableListOf<String>()

        val result = cleanupThenHostLogout(
            context = nullContext,
            cleanup = {
                calls += "cleanup"
                "cleanup warning"
            },
            logout = {
                calls += "logout"
                BackendResult.ok("logged out")
            }
        )

        assertEquals(listOf("cleanup", "logout"), calls)
        assertTrue(result.logoutResult.success)
        assertEquals("cleanup warning", result.cleanupWarning)
    }

    private companion object {
        val nullContext: Context = ContextWrapper(null)
    }
}
