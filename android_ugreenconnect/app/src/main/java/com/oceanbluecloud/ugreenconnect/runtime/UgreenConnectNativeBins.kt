package com.oceanbluecloud.ugreenconnect.runtime

import android.content.Context
import android.util.Log
import java.io.File

/**
 * Native binaries must be packaged as jniLibs *.so and patched to ET_DYN so Android
 * extracts them into nativeLibraryDir. Go defaults to ET_EXEC which is skipped at install.
 */
object UgreenConnectNativeBins {

    private const val TAG = "UgreenConnectNativeBins"

    const val HOST_LIB = "libugreenconnect_host.so"
    const val CORE_LIB = "libugreenconnect_core.so"

    data class Paths(
        val host: File,
        val core: File
    )

    fun resolve(context: Context): Paths {
        val libDir = context.applicationInfo.nativeLibraryDir
            ?: throw IllegalStateException("nativeLibraryDir is null")
        val paths = Paths(
            host = File(libDir, HOST_LIB),
            core = File(libDir, CORE_LIB)
        )
        val missing = listOf(
            HOST_LIB to paths.host,
            CORE_LIB to paths.core
        ).filter { !it.second.isFile }

        if (missing.isNotEmpty()) {
            val names = missing.joinToString { it.first }
            Log.e(
                TAG,
                "Missing native libs under $libDir: $names. " +
                    "Run src/build-android-arm64.ps1 (or .sh), rebuild the APK, and reinstall."
            )
            throw IllegalStateException(
                "Missing $names under $libDir. Run build-android-arm64 and rebuild the APK."
            )
        }
        return paths
    }
}
