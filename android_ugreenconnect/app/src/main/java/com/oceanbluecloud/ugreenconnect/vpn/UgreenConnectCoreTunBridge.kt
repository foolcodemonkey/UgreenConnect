package com.oceanbluecloud.ugreenconnect.vpn

import android.net.LocalSocket
import android.net.LocalSocketAddress
import android.os.Build
import android.os.ParcelFileDescriptor
import android.util.Log
import java.io.File
import java.io.FileDescriptor

object UgreenConnectCoreTunBridge {
    private const val TAG = "UgreenConnectCoreTun"
    private const val SOCKET_RELATIVE = "ugreenconnect/runtime/core-tun.sock"
    private const val ACK_TIMEOUT_MS = 5_000

    fun attachTunFd(filesDir: File): Boolean {
        val tunFd = UgreenConnectVpn.getTunFd()
        if (tunFd < 0) {
            Log.w(TAG, "attachTunFd: no tun fd available")
            return false
        }
        return sendCommand(
            filesDir = filesDir,
            command = 'A'.code.toByte(),
            fileDescriptors = arrayOf(ParcelFileDescriptor.fromFd(tunFd).fileDescriptor)
        )
    }

    fun detach(filesDir: File): Boolean {
        return sendCommand(filesDir = filesDir, command = 'D'.code.toByte(), fileDescriptors = null)
    }

    fun detachQuietly(filesDir: File): Boolean {
        return sendCommand(
            filesDir = filesDir,
            command = 'D'.code.toByte(),
            fileDescriptors = null,
            logFailures = false
        )
    }

    private fun sendCommand(
        filesDir: File,
        command: Byte,
        fileDescriptors: Array<FileDescriptor>?,
        logFailures: Boolean = true
    ): Boolean {
        val socketPath = File(filesDir, SOCKET_RELATIVE).absolutePath
        val socket = LocalSocket()
        return try {
            socket.connect(LocalSocketAddress(socketPath, LocalSocketAddress.Namespace.FILESYSTEM))
            if (!fileDescriptors.isNullOrEmpty()) {
                setFileDescriptorsForSend(socket, fileDescriptors)
            }
            socket.outputStream.write(byteArrayOf(command))
            socket.outputStream.flush()
            socket.soTimeout = ACK_TIMEOUT_MS
            val ack = socket.inputStream.read()
            if (ack != 0) {
                Log.w(TAG, "bridge command failed: path=$socketPath command=${command.toInt()} ack=$ack")
                false
            } else {
                Log.i(TAG, "bridge command OK: path=$socketPath command=${command.toInt()}")
                true
            }
        } catch (throwable: Throwable) {
            if (logFailures) {
                Log.e(TAG, "bridge command failed: ${throwable.message}", throwable)
            } else {
                Log.i(TAG, "bridge command skipped: ${throwable.message}")
            }
            false
        } finally {
            runCatching { socket.close() }
        }
    }

    private fun setFileDescriptorsForSend(socket: LocalSocket, fds: Array<FileDescriptor>) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            socket.setFileDescriptorsForSend(fds)
            return
        }
        val method = LocalSocket::class.java.getMethod(
            "setFileDescriptorsForSend",
            Array<FileDescriptor>::class.java
        )
        method.invoke(socket, fds as Any)
    }
}
